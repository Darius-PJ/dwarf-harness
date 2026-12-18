package inspection

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/launcher"
)

type storageTestOwner struct {
	Owner
	snapshot StorageSnapshot
}

func (o storageTestOwner) InspectionStorage(context.Context) (StorageSnapshot, error) {
	return o.snapshot, nil
}
func storageRows(t *testing.T, snapshot StorageSnapshot, diagnostic bool, veto Veto) []launcher.TimelineRow {
	t.Helper()
	q, err := NewStorage(context.Background(), storageTestOwner{snapshot: snapshot}, diagnostic, veto)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	rows := []launcher.TimelineRow{}
	for {
		page, err := q.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, page.Rows...)
		if !page.Next {
			break
		}
	}
	return rows
}
func TestStorageInventoryAndPrivacy(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seed, converter := "g"+strings.Repeat("1", 64), "t"+strings.Repeat("2", 64)
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, seed, "cache", "object"), []byte("12345"))
	write(filepath.Join(root, converter, "test2json.exe"), []byte("1234567"))
	live := filepath.Join(root, "live")
	write(filepath.Join(live, "private"), []byte("never count live run bytes"))
	retained := filepath.Join(root, "retained")
	native := filepath.Join(retained, "n")
	rootID, runID, groupID := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
	owner, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	marker := []byte(fmt.Sprintf(`{"format":1,"root_id":%q,"owner_sid":%q}`, rootID.String(), owner.Uid))
	fence := []byte(fmt.Sprintf(`{"format":1,"root_id":%q,"run_id":%q,"profile_name":%q,"profile_created":false,"state":"unconfirmed"}`, rootID.String(), runID.String(), "dwarf-harness-"+runID.String()))
	write(filepath.Join(native, "executor.json"), marker)
	write(filepath.Join(native, "runs", runID.String(), "fence.json"), fence)
	snapshot := StorageSnapshot{RunsRoot: root, SeedsRoot: root, KeysKnown: true, CurrentKeys: map[string]bool{seed: true}, Runs: []StorageRun{{Path: live, RunID: uuid.NewV7(), Live: true}, {Path: retained, RunID: groupID, State: "quarantined", Native: []StorageNative{{Path: native, RootID: rootID, RunID: runID}}}}}
	calls := 0
	diagnostic := storageRows(t, snapshot, true, func(class ContentClass, raw []byte) VetoResult {
		calls++
		if class != JSON || !json.Valid(raw) {
			t.Fatal("unbatched guard")
		}
		return Clean
	})
	if calls != 1 {
		t.Fatalf("guard ran %d times for one page", calls)
	}
	found := map[string]launcher.InspectionStorage{}
	for _, row := range diagnostic {
		found[row.Storage.Path] = *row.Storage
	}
	if found[filepath.Join(root, seed)].LogicalBytes != "5" || found[filepath.Join(root, seed)].Match != "current" || found[filepath.Join(root, converter)].LogicalBytes != "7" || found[filepath.Join(root, converter)].Match != "not_current" || found[live].State != "live" || found[live].LogicalBytes != "0" {
		t.Fatalf("incorrect passive inventory: %+v", found)
	}
	for _, path := range []string{filepath.Join(root, seed), filepath.Join(root, converter)} {
		if row := found[path]; row.State != "available" || !row.Complete {
			t.Fatalf("small directory reported incomplete: %+v", row)
		}
	}
	if runtime.GOOS == "windows" {
		row := found[retained]
		if row.LogicalBytes != strconv.Itoa(len(marker)+len(fence)) || row.NativeState != "unconfirmed" || row.ProfileState != "not_created" || row.State != "available" || !row.Complete {
			t.Fatalf("retained identities: %+v", row)
		}
	}
	for _, rows := range [][]launcher.TimelineRow{storageRows(t, snapshot, false, nil), storageRows(t, snapshot, true, nil), storageRows(t, snapshot, true, func(ContentClass, []byte) VetoResult { return Match })} {
		for _, row := range rows {
			if row.Storage.Path != "" {
				t.Fatal("unguarded local path escaped")
			}
		}
	}
	write(filepath.Join(native, "executor.json"), []byte("malformed"))
	for _, row := range storageRows(t, snapshot, true, func(ContentClass, []byte) VetoResult { return Clean }) {
		if row.ValidationID == groupID && (row.Storage.State != "unknown" || row.Storage.LogicalBytes != "0") {
			t.Fatalf("bad marker was walked: %+v", row)
		}
	}
	for _, path := range []string{filepath.Join(root, seed, "cache", "object"), filepath.Join(root, converter, "test2json.exe"), filepath.Join(live, "private"), filepath.Join(native, "runs", runID.String(), "fence.json")} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("inventory removed storage: %v", err)
		}
	}
}

func TestStorageTruncationLowerBound(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(root, "g"+strings.Repeat("3", 64))
	if err := os.Mkdir(seed, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range storageMaxEntries + 1 {
		if err := os.WriteFile(filepath.Join(seed, fmt.Sprintf("%04d", i)), []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rows := storageRows(t, StorageSnapshot{RunsRoot: root, SeedsRoot: root, KeysKnown: true}, true, func(ContentClass, []byte) VetoResult { return Clean })
	for _, row := range rows {
		if row.Storage.Category == "seed" {
			size, err := strconv.Atoi(row.Storage.LogicalBytes)
			if err != nil || row.Storage.State != "truncated" || row.Storage.Complete || size != (storageMaxEntries-1)*3 {
				t.Fatalf("cap claimed a complete size: %+v", row.Storage)
			}
			return
		}
	}
	t.Fatal("seed row missing")
}
