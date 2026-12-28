package agents

import (
	"context"
	"crypto/sha256"
	"slices"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// The accepted effect binds both envelopes and the command's ID and digest
// (folder, sandbox and online families). Keep just that metadata, not
// either record or the file, manifest, request or output objects. The index
// back into the selector gives a constant-time join even for a long-ago
// restore. The directory owns these immutable bytes, not the Reader.
type fileFact struct {
	key     directoryKey
	index   int
	typ     string
	payload []byte
}

func (f fileFact) charge() int { return 96 + len(f.typ) + len(f.payload) }

func (f fileFact) digest() ledger.Digest {
	h := sha256.New()
	h.Write([]byte(f.typ))
	h.Write(f.payload)
	return ledger.Digest(h.Sum(nil))
}

func (d *commandDirectory) rememberFile(key directoryKey, row *directoryRow, r ledger.Record) {
	if d.files == nil {
		d.files = make(map[uint64]fileFact)
		d.fileFloor = r.Seq
	}
	f := fileFact{key, len(d.rows[key].rows), r.Type, slices.Clone(r.Payload)}
	row.digest = f.digest()
	d.files[r.Seq] = f
	d.fileBytes += f.charge()
	// About 40,000 changes at the sizes measured. Past the cap, a start
	// goes back to reading the older ones from the history, one by one.
	// Each sequence is visited at most once over the incarnation.
	for d.fileBytes > 64<<20 && d.fileFloor <= r.Seq {
		if old, ok := d.files[d.fileFloor]; ok {
			d.fileBytes -= old.charge()
			delete(d.files, d.fileFloor)
		}
		d.fileFloor++
	}
}

func (h *historyIndex) fileFact(seq, through uint64) (fileFact, directoryRow, bool) {
	if h == nil || seq == 0 || seq > through {
		return fileFact{}, directoryRow{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	d := &h.directory
	f, ok := d.files[seq]
	if !ok || h.disabled || h.through < through || h.checksum != historyCoverageSum(h.through) || d.through != h.through || !d.valid(h.generation) {
		return fileFact{}, directoryRow{}, false
	}
	bucket := d.rows[f.key]
	if complete, valid := d.boundary(through); !valid || !complete || bucket.count != len(bucket.rows) || uint(f.index) >= uint(bucket.count) {
		return fileFact{}, directoryRow{}, false
	}
	row := bucket.rows[f.index]
	return f, row, row.sequence == seq && row.last <= through && d.validRow(f.key, row) && row.digest == f.digest()
}

// Decode again with the frozen codec. No visitor gets a pointer into the
// directory, and no failed join can turn into a negative answer.
func (h *historyIndex) fileCommand(seq, through uint64) (commandMatch, bool) {
	f, row, hit := h.fileFact(seq, through)
	if !hit || row.first+1 != seq || row.last != seq {
		return commandMatch{}, false
	}
	var folder ledger.RuntimeFolderChangeIntended
	var command ledger.RuntimeCommandRequested
	var err error
	switch f.typ {
	case ledger.TypeRuntimeOnlineServiceChanged, ledger.TypeRuntimeOnlineActionRequested, ledger.TypeRuntimeOnlineActionEnded:
		v, err := decodeOnlineEffect(f.typ, f.payload)
		if err != nil || v.CommandID != row.link {
			return commandMatch{}, false
		}
		cmd := ledger.Command{CommandID: v.CommandID, SubmissionSHA256: v.SubmissionSHA256}
		return commandMatch{found: true, command: cmd, online: &onlineGroup{seq, f.typ, cmd, v.Submission}}, true
	case ledger.TypeRuntimeFolderChangeIntended:
		folder, err = ledger.DecodeRuntimeFolderChangeIntended(f.payload)
	case ledger.TypeRuntimeFolderChangeResult:
		v, e := ledger.DecodeRuntimeFolderChangeResult(f.payload)
		folder, err = ledger.RuntimeFolderChangeIntended(v), e
	case ledger.TypeRuntimeCommandRequested:
		command, err = ledger.DecodeRuntimeCommandRequested(f.payload)
	case ledger.TypeRuntimeCommandReturning:
		v, e := ledger.DecodeRuntimeCommandReturning(f.payload)
		command, err = ledger.RuntimeCommandRequested(v), e
	case ledger.TypeRuntimeCommandEnded:
		v, e := ledger.DecodeRuntimeCommandEnded(f.payload)
		command, err = ledger.RuntimeCommandRequested(v), e
	default:
		return commandMatch{}, false
	}
	if err != nil || !validID(row.link) {
		return commandMatch{}, false
	}
	if folder.CommandID == row.link {
		cmd := ledger.Command{CommandID: row.link, SubmissionSHA256: folder.SubmissionSHA256}
		return commandMatch{found: true, command: cmd, folder: &folderGroup{seq, cmd, folder.Submission}}, true
	}
	if command.CommandID == row.link {
		cmd := ledger.Command{CommandID: row.link, SubmissionSHA256: command.SubmissionSHA256}
		return commandMatch{found: true, command: cmd, sandbox: &commandGroup{seq, f.typ, cmd, command.Submission}}, true
	}
	return commandMatch{}, false
}

// A progress fold selects at most two receipts. On any miss let the normal
// suspended fold do the entire selection, preserving its duplicate checks.
func (h *historyIndex) fileProgress(ctx context.Context, key directoryKey, after, through uint64) ([]commandMatch, bool) {
	rows, hit, err := h.occurrences(key, after, through)
	if !hit || err != nil || len(rows) > 2 {
		return nil, false
	}
	var matches []commandMatch
	for _, row := range rows {
		m, ok := h.fileCommand(row.sequence, through)
		if !ok || ctx.Err() != nil ||
			key.kind == directoryFolderResult && (m.folder == nil || row.linkSequence != after) ||
			key.kind == directoryCommandProgress && m.sandbox == nil ||
			key.kind == directoryOnlineEnd && (m.online == nil || m.online.typ != ledger.TypeRuntimeOnlineActionEnded || m.online.end().RequestSequence != int64(after)) {
			return nil, false
		}
		matches = append(matches, m)
	}
	return matches, true
}
