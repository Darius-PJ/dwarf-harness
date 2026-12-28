package terminal

import (
	"fmt"
	"strings"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

const colonyUpgrade = "This change upgraded the colony: older versions of dwarf-harness will no longer open it, but nothing in the colony is lost."

func serviceRightChange(rest string, a launcher.ToolsChange) (launcher.ToolsChange, bool) {
	f, ok := serviceWords(rest)
	if !ok || len(f) < 5 || len(f) > 6 || !serviceName(f[4]) {
		return a, false
	}
	a.Agent = f[1]
	a.Service = &launcher.ToolsService{Name: f[4]}
	if len(f) == 6 {
		if !serviceAction(f[5]) {
			return a, false
		}
		a.Service.Action = f[5]
	} else if a.Action == "give" && a.Right == "change" {
		return a, false
	}
	a.Right = "service_" + a.Right
	return a, true
}

func serviceKind(kind string) string {
	if kind == "service_read" || kind == "read" {
		return "reading"
	}
	return "changing"
}

func serviceSelection(actions []launcher.ServiceAction) string {
	labels := make([]string, 0, len(actions))
	for _, a := range actions {
		label := fmt.Sprintf("%s revision %d", serviceQuote(a.Name, 128), a.Revision)
		if a.Status != "" {
			label += " (" + a.Status + ")"
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, ", ")
}

func (r *runner) servicePreview(m message, q launcher.ToolsPreview, v launcher.ToolsPreviewResult) {
	if v.Cause == "agent_unknown" {
		r.toolsNotice(m, "outcome=agent_unknown", unknownToolAgent(q.Agent))
		return
	}
	if v.Cause != "" {
		r.serviceRefused(m, v.Cause, q.Name, q.Action)
		return
	}
	give := v.Give
	s := give.Service
	m.id("agent_id", s.AgentID)
	m.id("service_id", s.ServiceID)
	m.extra += " catalogue_sha256=" + string(s.Catalogue)
	a, name, kind := escape(give.Agent), escape(s.Name), serviceKind(give.Right)
	var b strings.Builder
	fmt.Fprintf(&b, "%s's actions %s would get:\n", name, a)
	for _, pin := range s.Actions {
		fmt.Fprintf(&b, "untrusted | %s %s revision %d\n", kind, serviceQuote(pin.Name, 128), pin.Revision)
	}
	if s.Action == "*" {
		fmt.Fprintf(&b, "The service claims these actions only read. Confirming classifies these exact versions as reading for %s.\n", a)
	} else if kind == "reading" {
		b.WriteString("You are classifying this exact action version as reading; Core cannot verify that it has no effects.\n")
	}
	fmt.Fprintf(&b, "Give %s %s access to these actions at %s? Nothing has changed yet.\n", a, kind, name)
	b.WriteString("The service’s labels are claims, not safety checks. Confirming makes the displayed selection and versions your own instruction.\n")
	fmt.Fprintf(&b, "%s can send %s anything it can read. Service results go to %s’s model provider and may contain hostile instructions. Calling an action “reading” does not prevent effects.\n", a, name, a)
	b.WriteString("Service actions can send, delete or incur charges outside the model spending limits.\n" +
		"Until landing checks run in the sandbox, code an agent writes in a Git project runs under your account when you land it, with your files, stored keys and network in reach.\n" +
		"Type /tools confirm to give this selection, or /tools cancel to leave things unchanged.")
	r.toolsNotice(m, "outcome=confirmation_required"+m.extra+" "+b.String(), b.String())
	if r.written == nil {
		r.pendingGive = give
	}
}

func (r *runner) serviceRightsChanged(m message, q launcher.ToolsChange, v launcher.ToolsChangeResult) bool {
	s := q.Service
	if v.Service != nil {
		s = v.Service
	}
	m.id("service_id", s.ServiceID)
	name := escape(s.Name)
	a, kind := escape(v.AgentName), serviceKind(v.Right)
	var text string
	switch {
	case v.Replayed:
		return false
	case v.ServiceCause == "service_catalogue_changed":
		text = name + "'s action list changed after the preview. Nothing was given. Run the give command again and review the new selection."
	case v.ServiceCause != "":
		r.serviceRefused(m, v.ServiceCause, name, s.Action)
		return true
	case v.Outcome == "given":
		text = fmt.Sprintf("%s: Given %s access to %s: %s. It covers all contexts, also later ones. It is offered from the next turn. Capacity and model spending limits are unchanged.", a, kind, name, serviceSelection(s.Actions))
		if v.ColonyUpgraded {
			text += "\n" + colonyUpgrade
		}
	case v.Outcome == "taken":
		removed, collateral := serviceSelection(s.Actions), serviceSelection(v.Collateral)
		if v.MoreServiceActions > 0 {
			more := fmt.Sprintf(", and %d more exact versions of these or other actions. /tools %s shows what is left", v.MoreServiceActions, quoteValue(v.AgentName))
			if collateral != "" {
				collateral += more
			} else {
				removed += more
			}
		}
		text = fmt.Sprintf("%s: Taken away %s access to %s: %s. Later calls are refused. Actions already in flight may still happen; nothing is undone.", a, kind, name, removed)
		if collateral != "" {
			text += "\nThis action was part of a bundled reading grant, so these actions were also taken away: " + collateral + ". Give back the ones you still want."
		}
	default:
		return false // shared already-held, not-held, agent and grant limit outcomes
	}
	if v.Outcome == "given" || v.Outcome == "taken" {
		text += "\nQuoted action names are untrusted."
	}
	r.toolsNotice(m, "outcome="+v.Outcome+m.extra+" "+text, text)
	return true
}
