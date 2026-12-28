package agents

import (
	"context"
	"errors"
	"unicode/utf8"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
	"github.com/Darius-PJ/dwarf-harness/internal/core/webread"
)

// Parse before command comparison: equivalent spellings must recover the
// same receipt. Omission on a take is distinct from an empty site.
func selectWeb(request ToolRightsChange, sub *ledger.ToolRightsSubmission, result *ToolRightsResult) error {
	web := request.Web
	if request.AllWebsitesConfirmed && (web == nil || !web.All || request.Action != "give") {
		return ErrInvalid
	}
	if sub.Right != "web" {
		if web != nil {
			return ErrInvalid
		}
		return nil
	}
	if sub.WorkspaceID != (uuid.UUID{}) || request.FolderPath != "" || sub.Action != "give" && sub.Action != "take" {
		return ErrInvalid
	}
	if web == nil {
		if sub.Action == "give" {
			result.Outcome = ToolsSiteInvalid
		}
		return nil
	}
	if web.All {
		if web.Site != "" {
			return ErrInvalid
		}
		sub.Web.Access = "all_public"
		return nil
	}
	site, ok := webread.ParseSite(web.Site)
	if !ok {
		result.Outcome = ToolsSiteInvalid
		if site.Valid() {
			result.SuggestedSite = webread.SiteText(site)
		}
		return nil
	}
	sub.Web = ledger.ToolRightsWeb{Access: "site", Origin: site}
	result.Site = webread.SiteText(site)
	return nil
}

// PublicAccessRemains reports whether the owner's all-public grant still
// applies after the change. Check a removed literal outside the service lock:
// deciding whether it is local can require enumerating network interfaces.
func (r ToolRightsResult) PublicAccessRemains() bool {
	return r.AllPublicHeld && (r.Outcome != ToolsTaken || r.Site == "" || !webread.Local(r.Receipt.Submission.Web.Origin))
}

type webSiteCheck struct {
	origin ledger.WebSite
	local  bool
}

var errWebUnlisted = errors.New("agents: website outside held regions")

// Prefer the first exact grant in ID order, then the first all-public one.
// Only a live grant that fails the region check makes a site disclosable.
func (s *Service) webGrantLocked(ctx context.Context, reads *historyReadSet, origin ledger.Origin, site webSiteCheck) (uuid.UUID, error) {
	var public uuid.UUID
	refusal := ErrDenied
	for _, id := range s.ownGrantIDs(origin) {
		g := s.p.grants[id].agentGrant
		if g == nil || g.Region.Kind != "web" {
			continue
		}
		err := s.authorizeWeb(ctx, reads, origin, id, &site, s.p.through)
		switch err {
		case nil:
			if g.Region.Access == "site" {
				return id, nil
			}
			if public == (uuid.UUID{}) {
				public = id
			}
		case errWebUnlisted:
			refusal = errWebUnlisted
		case ErrDenied:
		default:
			return uuid.UUID{}, err
		}
	}
	if public != (uuid.UUID{}) {
		return public, nil
	}
	return uuid.UUID{}, refusal
}

func (s *Service) webGrant(ctx context.Context, origin ledger.Origin, site ledger.WebSite) (uuid.UUID, error) {
	check := webSiteCheck{site, webread.Local(site)}
	ids := submissionIDs{origin.AgentID, origin.SessionID, origin.ContextID}
	return queryHistory(ctx, s, &ids, func(reads *historyReadSet) (uuid.UUID, error) {
		return s.webGrantLocked(ctx, reads, origin, check)
	})
}

// Each hop and each disclosure gate rechecks the asked site under the
// recorded grant. Other origins need a current grant at this same prefix.
func (s *Service) checkWebRead(ctx context.Context, t *loopTurn, inv *loopInvocation, sites []webSiteCheck) error {
	ids := submissionIDs{t.origin.AgentID, t.origin.SessionID, t.origin.ContextID}
	_, err := queryHistory(ctx, s, &ids, func(reads *historyReadSet) (struct{}, error) {
		if err := s.authorizeWeb(ctx, reads, t.origin, inv.started.start.GrantID, &sites[0], s.p.through); err != nil {
			// If the asked address became local, that is not a region
			// miss on the redirect destination.
			if err == errWebUnlisted && len(sites) > 1 {
				return struct{}{}, ErrDenied
			}
			return struct{}{}, err
		}
		for _, site := range sites[1:] {
			if _, err := s.webGrantLocked(ctx, reads, t.origin, site); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	return err
}

func (s *Service) webDisclosure(ctx context.Context, t *loopTurn, inv *loopInvocation) error {
	asked := inv.normalized.webAddress.Site()
	sites := []webSiteCheck{{asked, webread.Local(asked)}}
	for _, site := range inv.webSites {
		if site != asked {
			sites = append(sites, webSiteCheck{site, webread.Local(site)})
		}
	}
	return s.checkWebRead(ctx, t, inv, sites)
}

type webFailure struct {
	Trust        string `json:"trust,omitempty"`
	Cause        string `json:"cause"`
	Site         string `json:"site,omitempty"`
	Refusal      string `json:"refusal,omitempty"`
	NeededMicros *int64 `json:"needed_micros,omitempty"`
	HTTPStatus   *int   `json:"http_status,omitempty"`
}

func webOutcome(cause string) string {
	switch cause {
	case webread.SiteUnlisted, webread.RedirectUnlisted, webread.AddressLocal:
		return "denied"
	case webread.Unreachable, webread.TLSFailed, webread.HTTPStatus, webread.RedirectRefused, webread.NotText:
		return "unavailable"
	case webread.TooLarge:
		return "too_large"
	}
	return ""
}

func webCorrection(f *webread.Failure) *modelToolCorrection {
	code := webOutcome(f.Cause)
	if code == "" || !f.Site.Valid() {
		return &modelToolCorrection{Code: "denied"}
	}
	w := &webFailure{Trust: "untrusted_web", Cause: f.Cause, Site: webread.SiteText(f.Site)}
	if f.Cause == webread.HTTPStatus {
		w.HTTPStatus = &f.HTTPStatus
	}
	return &modelToolCorrection{Code: code, Web: w}
}

// Nothing below Read can return a retryable error to the turn loop.
func (r *loopRuntime) readWeb(t *loopTurn, inv *loopInvocation) (any, *modelToolCorrection, error) {
	s := r.service
	if err := s.enter(t.ctx); err != nil {
		return nil, nil, err
	}
	defer s.active.Done()
	address := inv.normalized.webAddress
	page, failure := webread.Read(t.ctx, address, func(site ledger.WebSite, local bool) webread.Decision {
		sites := []webSiteCheck{{site, local}}
		if asked := address.Site(); site != asked {
			sites = []webSiteCheck{{asked, webread.Local(asked)}, {site, local}}
		}
		switch s.checkWebRead(t.ctx, t, inv, sites) {
		case nil:
			return webread.Allowed
		case errWebUnlisted:
			return webread.Unlisted
		default:
			return webread.Refused
		}
	})
	if t.ctx.Err() != nil {
		return nil, nil, ErrUnavailable
	}
	if failure != nil {
		return nil, webCorrection(failure), ErrUnavailable
	}
	inv.webSites = page.Sites
	text, err := page.Text()
	if err != nil {
		return nil, webCorrection(&webread.Failure{Cause: webread.NotText, Site: page.URL.Site()}), ErrUnavailable
	}
	result, err := webResult(inv.id, page, text, inv.normalized.webStart, int(t.policy.MaxResultBytes))
	return result, nil, err
}

type webData struct {
	Trust          string        `json:"trust"`
	SourceURL      string        `json:"source_url"`
	ContentType    string        `json:"content_type"`
	ReceivedBytes  int64         `json:"received_bytes"`
	ReceivedSHA256 ledger.Digest `json:"received_sha256"`
	Truncated      bool          `json:"truncated"`
	NextStart      int           `json:"next_start,omitempty"`
	Text           string        `json:"text"`
}

// Search by escaped envelope size, not runes or body size. Try the complete
// suffix first: a final page doesn't need a next_start member.
func webResult(id uuid.UUID, page webread.Page, text string, start, limit int) (webData, error) {
	data := webData{Trust: "untrusted_web", SourceURL: page.URL.Full(), ContentType: page.MediaType, ReceivedBytes: page.Size, ReceivedSHA256: page.SHA256}
	start = min(start, len(text))
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	fits := func() bool {
		return len(modelJSON(loopToolEnvelope{Schema: 1, ToolID: id, Status: "ok", Data: data})) <= limit
	}
	if len(text)-start <= limit {
		data.Text = text[start:]
		if fits() {
			return data, nil
		}
	}
	data.Truncated = true
	lo, hi := start+1, min(start+limit, len(text)-1)
	best := start
	for lo <= hi {
		mid := (lo + hi) / 2
		end := mid
		for !utf8.RuneStart(text[end]) {
			end--
		}
		data.Text, data.NextStart = text[start:end], end
		if fits() {
			best, lo = end, mid+1
		} else {
			hi = end - 1
		}
	}
	if best == start {
		return webData{}, ErrTooLarge
	}
	data.Text, data.NextStart = text[start:best], best
	return data, nil
}
