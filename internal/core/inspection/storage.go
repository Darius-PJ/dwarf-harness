package inspection

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
	"github.com/Darius-PJ/dwarf-harness/internal/core/validation"
	"github.com/Darius-PJ/dwarf-harness/internal/core/winexec"
)

const storageMaxEntries = 4096
const storageMaxDepth = 12

type StorageNative struct {
	Path          string
	RootID, RunID uuid.UUID
}
type StorageRun struct {
	Path   string
	RunID  uuid.UUID
	State  string
	Live   bool
	Native []StorageNative
}
type StorageSnapshot struct {
	Through             uint64
	RunsRoot, SeedsRoot string
	CurrentKeys         map[string]bool
	KeysKnown           bool
	Runs                []StorageRun
}

type StorageQuery struct {
	id                 uuid.UUID
	through            int64
	observed           int64
	diagnostic, closed bool
	veto               Veto
	rows               []launcher.TimelineRow
}

func NewStorage(ctx context.Context, owner Owner, diagnostic bool, veto Veto) (*StorageQuery, error) {
	if owner == nil {
		return nil, fail("inspection_not_ready")
	}
	snapshot, err := owner.InspectionStorage(ctx)
	if err != nil {
		return nil, sourceFailure(err)
	}
	if snapshot.Through > math.MaxInt64 {
		return nil, fail("inspection_range_too_large")
	}
	q := &StorageQuery{id: uuid.NewV7(), through: int64(snapshot.Through), observed: time.Now().UTC().UnixNano(), diagnostic: diagnostic, veto: veto}
	inventory := storageInventory{remaining: storageMaxEntries, snapshot: snapshot, ctx: ctx}
	q.rows = inventory.read()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return q, nil
}
func (q *StorageQuery) ID() uuid.UUID { return q.id }
func (q *StorageQuery) Close() error  { q.closed = true; q.rows = nil; return nil }
func (q *StorageQuery) Next(ctx context.Context) (launcher.InspectionPage, error) {
	if q.closed {
		return launcher.InspectionPage{}, fail("inspection_cursor_lost")
	}
	if err := ctx.Err(); err != nil {
		_ = q.Close()
		return launcher.InspectionPage{}, err
	}
	mode := "ordinary"
	if q.diagnostic {
		mode = "diagnostic"
	}
	page := launcher.InspectionPage{QueryID: q.id, ThroughSequence: q.through, Mode: mode, Kind: "storage", ObservedUTCNS: q.observed, Rows: []launcher.TimelineRow{}}
	consumed := 0
	for _, source := range q.rows {
		if len(page.Rows) == launcher.MaxInspectionRows {
			break
		}
		row := source
		value := *row.Storage
		row.Storage = &value
		if !q.diagnostic {
			row.Storage.Path = ""
		}
		page.Rows = append(page.Rows, row)
		raw, err := json.Marshal(page)
		if err != nil {
			_ = q.Close()
			return launcher.InspectionPage{}, err
		}
		if len(raw) > launcher.MaxInspectionBytes {
			page.Rows = page.Rows[:len(page.Rows)-1]
			if len(page.Rows) == 0 {
				_ = q.Close()
				return launcher.InspectionPage{}, fail("inspection_row_too_large")
			}
			break
		}
		consumed++
	}
	q.rows = q.rows[consumed:]
	if q.diagnostic {
		paths := make([]string, 0, len(page.Rows))
		for _, row := range page.Rows {
			paths = append(paths, row.Storage.Path)
		}
		raw, err := json.Marshal(paths)
		if err != nil {
			_ = q.Close()
			return launcher.InspectionPage{}, err
		}
		result := GuardUnavailable
		if q.veto != nil {
			result = q.veto(JSON, raw)
		}
		if result != Clean {
			for i := range page.Rows {
				page.Rows[i].Storage.Path = ""
				page.Rows[i].Withheld = "content_withheld"
				if result == GuardUnavailable {
					page.Rows[i].Withheld = "credential_guard_unavailable"
				}
			}
		}
	}
	page.Next = len(q.rows) > 0
	if !page.Next {
		_ = q.Close()
	}
	return page, nil
}

type storageInventory struct {
	remaining int
	snapshot  StorageSnapshot
	ctx       context.Context
}

func storageKey(name string, prefix byte) bool {
	if len(name) != 65 || name[0] != prefix || strings.ToLower(name) != name {
		return false
	}
	_, err := hex.DecodeString(name[1:])
	return err == nil
}
func (s *storageInventory) entries(path string) ([]os.DirEntry, bool) {
	if s.remaining <= 0 || s.ctx.Err() != nil {
		return nil, false
	}
	entries, err := winexec.ReadInspectionDirectory(path, s.remaining)
	s.remaining -= len(entries)
	return entries, errors.Is(err, io.EOF)
}
func (s *storageInventory) tree(path string, depth int) (*big.Int, bool) {
	total := new(big.Int)
	if s.ctx.Err() != nil {
		return total, false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return total, false
	}
	if info.Mode().IsRegular() {
		if info.Size() < 0 {
			return total, false
		}
		return total.SetInt64(info.Size()), true
	}
	if !info.IsDir() || depth >= storageMaxDepth {
		return total, false
	}
	entries, complete := s.entries(path)
	for _, entry := range entries {
		size, ok := s.tree(filepath.Join(path, entry.Name()), depth+1)
		total.Add(total, size)
		complete = complete && ok
	}
	return total, complete
}
func (s *storageInventory) read() []launcher.TimelineRow {
	rows := []launcher.TimelineRow{}
	add := func(value launcher.InspectionStorage, run uuid.UUID) {
		value.Item = int64(len(rows) + 1)
		rows = append(rows, launcher.TimelineRow{Kind: "storage", ValidationID: run, Storage: &value})
	}
	roots := []string{s.snapshot.RunsRoot}
	if s.snapshot.SeedsRoot != s.snapshot.RunsRoot {
		roots = append(roots, s.snapshot.SeedsRoot)
	}
	known := map[string]StorageRun{}
	for _, run := range s.snapshot.Runs {
		known[filepath.Clean(run.Path)] = run
	}
	fallbacks := map[string]validation.SeedFallback{}
	for _, observation := range validation.SeedFallbacks() {
		if filepath.Clean(filepath.Dir(observation.Root)) == filepath.Clean(s.snapshot.SeedsRoot) {
			fallbacks[filepath.Clean(observation.Root)] = observation
		}
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		entries, listed := s.entries(root)
		slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		totals := map[string]*big.Int{"seed_root": new(big.Int), "runs_root": new(big.Int)}
		complete := map[string]bool{"seed_root": listed, "runs_root": listed}
		for _, entry := range entries {
			path := filepath.Join(root, entry.Name())
			category := "run"
			rootCategory := "runs_root"
			advice := "retain_run"
			match := "not_applicable"
			if root == s.snapshot.SeedsRoot && storageKey(entry.Name(), 'g') {
				category = "seed"
				rootCategory = "seed_root"
				advice = "seed_delete_safe"
			}
			if root == s.snapshot.SeedsRoot && storageKey(entry.Name(), 't') {
				category = "converter"
				rootCategory = "seed_root"
				advice = "converter_stop_host"
			}
			if category != "run" {
				match = "not_current"
				if !s.snapshot.KeysKnown {
					match = "unknown"
				}
				if s.snapshot.CurrentKeys[entry.Name()] {
					match = "current"
				}
			}
			value := launcher.InspectionStorage{Category: category, State: "available", LogicalBytes: "0", Match: match, Path: path, Advice: advice, NativeState: "not_applicable", ProfileState: "not_applicable"}
			run, recorded := known[filepath.Clean(path)]
			canWalk := category != "run"
			if category == "run" {
				value.State = "unknown"
				if recorded {
					value.RecordedState = run.State
					if run.Live {
						value.State = "live"
					} else if len(run.Native) > 0 {
						canWalk = true
						for _, native := range run.Native {
							result, err := winexec.InspectRetained(native.Path, native.RootID, native.RunID)
							if err != nil {
								canWalk = false
								value.NativeState, value.ProfileState = "unknown", "unknown"
								break
							}
							value.NativeState, value.ProfileState = result.State, result.ProfileState
							if result.ProfilePath != "" {
								add(launcher.InspectionStorage{Category: "profile", State: "available", LogicalBytes: "0", Match: "not_applicable", Path: result.ProfilePath, Advice: "retain_run", NativeState: result.State, ProfileState: result.ProfileState}, run.RunID)
							}
						}
					}
				}
			}
			size := new(big.Int)
			if canWalk {
				size, value.Complete = s.tree(path, 1)
				value.State = "available"
				if !value.Complete {
					value.State = "truncated"
				}
			}
			value.LogicalBytes = size.String()
			totals[rootCategory].Add(totals[rootCategory], size)
			complete[rootCategory] = complete[rootCategory] && value.Complete
			if observation, ok := fallbacks[filepath.Clean(path)]; ok {
				value.FallbackCause, value.FallbackCount = observation.Cause, observation.Count
				delete(fallbacks, filepath.Clean(path))
			}
			add(value, run.RunID)
		}
		for _, category := range []string{"runs_root", "seed_root"} {
			if category == "seed_root" && root != s.snapshot.SeedsRoot || category == "runs_root" && root != s.snapshot.RunsRoot {
				continue
			}
			state := "available"
			if !complete[category] {
				state = "truncated"
			}
			if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
				state = "missing"
			}
			add(launcher.InspectionStorage{Category: category, State: state, LogicalBytes: totals[category].String(), Complete: complete[category], Match: "not_applicable", Path: root, NativeState: "not_applicable", ProfileState: "not_applicable"}, uuid.UUID{})
		}
	}
	observations := make([]validation.SeedFallback, 0, len(fallbacks))
	for _, value := range fallbacks {
		observations = append(observations, value)
	}
	slices.SortFunc(observations, func(a, b validation.SeedFallback) int { return strings.Compare(a.Root, b.Root) })
	for _, observation := range observations {
		match := "not_current"
		if !s.snapshot.KeysKnown {
			match = "unknown"
		}
		if s.snapshot.CurrentKeys[filepath.Base(observation.Root)] {
			match = "current"
		}
		add(launcher.InspectionStorage{Category: "seed", State: "missing", LogicalBytes: "0", Match: match, Path: observation.Root, Advice: "seed_delete_safe", NativeState: "not_applicable", ProfileState: "not_applicable", FallbackCause: observation.Cause, FallbackCount: observation.Count}, uuid.UUID{})
	}
	return rows
}
