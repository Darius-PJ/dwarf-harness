package validation

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// CanaryTemplate returns the exact definition body for a supported adapter pair.
// Substitution is host-owned; templates supplied by a caller are never executed.
func CanaryTemplate(adapter string, version int64) ([]byte, error) {
	if version == 1 {
		switch adapter {
		case "go-test-json":
			return []byte(canaryTemplate), nil
		case "python-unittest":
			return []byte(unittestCanaryTemplate), nil
		}
	}
	return nil, ledger.ErrUnsupportedValidation
}

const canaryTemplate = `package %s

import (
	"os"
	"testing"
)

func TestDwarfCanaryV1(t *testing.T) {
	t.Logf("DWARF_CANARY_V1:%%s:%%d", %s, os.Getpid())
	t.Errorf("dwarf sentinel expected failure")
}
`

type canaryBinding struct {
	Protocol       string        `json:"protocol"`
	AttemptID      uuid.UUID     `json:"attempt_id"`
	RunID          uuid.UUID     `json:"run_id"`
	BindingSHA256  ledger.Digest `json:"binding_sha256"`
	TemplateSHA256 ledger.Digest `json:"template_sha256"`
	Nonce          string        `json:"nonce"`
}

func makeCanary(q ledger.ValidationAttemptQueued, c ledger.CheckSpec) ([]byte, canaryBinding, ledger.Digest, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, canaryBinding{}, ledger.Digest{}, err
	}
	binding := canaryBinding{c.Canary.Protocol, q.AttemptID, q.RunID, q.BindingSHA256, c.Canary.TemplateSHA256, hex.EncodeToString(nonce[:])}
	preimage, err := json.Marshal(binding)
	if err != nil {
		return nil, binding, ledger.Digest{}, err
	}
	if c.Adapter == "python-unittest" {
		return []byte(strings.ReplaceAll(unittestCanaryTemplate, "<nonce>", binding.Nonce)), binding, sha256.Sum256(preimage), nil
	}
	return fmt.Appendf(nil, canaryTemplate, c.Canary.PackageName, strconv.Quote(string(preimage))), binding, sha256.Sum256(preimage), nil
}

// AdapterDigest binds the host executable and exact adapter source bytes.
func AdapterDigest(runner ledger.Digest, adapter string, version int64) (ledger.Digest, error) {
	template, err := CanaryTemplate(adapter, version)
	if err != nil {
		return ledger.Digest{}, err
	}
	if adapter == "python-unittest" {
		b, _ := json.Marshal(struct {
			Schema         int           `json:"schema"`
			RunnerSHA256   ledger.Digest `json:"runner_sha256"`
			Adapter        string        `json:"adapter"`
			AdapterVersion int64         `json:"adapter_version"`
			TemplateSHA256 ledger.Digest `json:"template_sha256"`
			DriverSHA256   ledger.Digest `json:"driver_sha256"`
		}{1, runner, adapter, version, sha256.Sum256(template), sha256.Sum256([]byte(unittestDriver))})
		return sha256.Sum256(b), nil
	}
	b, _ := json.Marshal(struct {
		Schema         int           `json:"schema"`
		RunnerSHA256   ledger.Digest `json:"runner_sha256"`
		Adapter        string        `json:"adapter"`
		AdapterVersion int           `json:"adapter_version"`
		TemplateSHA256 ledger.Digest `json:"template_sha256"`
	}{1, runner, "go-test-json", 1, sha256.Sum256(template)})
	return sha256.Sum256(b), nil
}

func goArguments(c ledger.CheckSpec) ([]string, error) {
	if c.WallMS > int64((1<<63-1)/time.Millisecond) {
		return nil, ledger.ErrUnsupportedValidation
	}
	pattern, err := goTestPattern(c)
	if err != nil {
		return nil, err
	}
	return []string{"test", "-json", "-count=1", "-p=1", "-vet=off", "-timeout=" + (time.Duration(c.WallMS) * time.Millisecond).String(), "-run=" + pattern, c.Package}, nil
}

func goTestPattern(c ledger.CheckSpec) (string, error) {
	if len(c.Inventory) == 0 {
		return "", ledger.ErrUnsupportedValidation
	}
	pkg := c.Inventory[0].Package
	var names []string
	for _, node := range c.Inventory {
		if node.Package != pkg {
			return "", ledger.ErrUnsupportedValidation
		}
		top, _, _ := strings.Cut(node.Name, "/")
		if node.Parent == "" && node.Name != top {
			return "", ledger.ErrUnsupportedValidation
		}
		if node.Parent != "" {
			at := strings.LastIndexByte(node.Name, '/')
			if at < 0 || node.Parent != node.Name[:at] {
				return "", ledger.ErrUnsupportedValidation
			}
		}
		names = append(names, top)
	}
	names = append(names, c.Canary.TestName)
	slices.Sort(names)
	names = slices.Compact(names)
	for i := range names {
		names[i] = regexp.QuoteMeta(names[i])
	}
	return "^(" + strings.Join(names, "|") + ")$", nil
}
