package agents

import (
	"bytes"
	"cmp"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"slices"
	"sync"
	"uuid"

	"github.com/Darius-PJ/dwarf-harness/contract/ledger"
)

// These are discardable proofs about an accepted prefix, not authority. All
// accesses share the projection's Service.mu (or its exclusive Open replay).
// Checksums detect accidental damage; they are not same-process security seals.
type identityMaxima struct {
	task, work, grant, assignment uuid.UUID
	through                       uint64
	known                         bool
	checksum                      uint32
}

func newIdentityMaxima() identityMaxima {
	m := identityMaxima{known: true}
	m.checksum = m.sum()
	return m
}

func (m identityMaxima) sum() uint32 {
	var data [72]byte
	copy(data[0:16], m.task[:])
	copy(data[16:32], m.work[:])
	copy(data[32:48], m.grant[:])
	copy(data[48:64], m.assignment[:])
	binary.LittleEndian.PutUint64(data[64:], m.through)
	return crc32.ChecksumIEEE(data[:])
}

func (m identityMaxima) valid(through uint64) bool {
	return m.known && m.through == through && m.checksum == m.sum()
}

// A zero task with a valid accepted stamp means known never assigned. The zero
// value of the whole hint is unknown. Reassignment keeps the old context's task.
type contextAssociation struct {
	task     uuid.UUID
	accepted uint64
	checksum uint32
}

func (h contextAssociation) sum(key scopeKey) uint32 {
	var data [56]byte
	copy(data[0:16], key.agent[:])
	copy(data[16:32], key.context[:])
	copy(data[32:48], h.task[:])
	binary.LittleEndian.PutUint64(data[48:], h.accepted)
	return crc32.ChecksumIEEE(data[:])
}

func (p *projection) contextAssociation(key scopeKey, through uint64) (uuid.UUID, bool) {
	// The coverage check rules out historical/future queries and incomplete
	// replay. Unchanged contexts keep their own stamps across later commits.
	if through != p.through || !p.identities.valid(through) {
		return uuid.UUID{}, false
	}
	state := p.scopes[key]
	if state == nil {
		return uuid.UUID{}, false
	}
	h := state.association
	if h.accepted == 0 || h.accepted > through || h.checksum != h.sum(key) {
		return uuid.UUID{}, false
	}
	return h.task, true
}

func (p *projection) setContextAssociation(key scopeKey, task uuid.UUID, through uint64) {
	if state := p.scopes[key]; state != nil {
		h := contextAssociation{task: task, accepted: through}
		h.checksum = h.sum(key)
		state.association = h
	}
}

func (p *projection) identityAbsent(id, maximum uuid.UUID, through uint64) bool {
	return through == p.through && p.identities.valid(through) && bytes.Compare(id[:], maximum[:]) > 0
}

func widenIdentity(maximum *uuid.UUID, id uuid.UUID) {
	if bytes.Compare(id[:], maximum[:]) > 0 {
		*maximum = id
	}
}

// publishHistory runs only after the entire commit is accepted, immediately
// before publishing p.through. It also covers the preflighted live-review path,
// which introduces none of these identities but still advances coverage.
func (p *projection) publishHistory(g *privateGroup, scoped *scopedGroup, through uint64) {
	m := p.identities
	if m.valid(p.through) {
		if scoped != nil {
			if scoped.task != nil {
				widenIdentity(&m.task, scoped.task.TaskID)
				if scoped.task.Assignment != nil {
					widenIdentity(&m.assignment, scoped.task.Assignment.AssignmentID)
				}
			}
			if scoped.issue != nil {
				widenIdentity(&m.grant, scoped.issue.GrantID)
			}
			if scoped.admission != nil {
				widenIdentity(&m.work, scoped.admission.WorkID)
			}
		}
		m.through = through
		m.checksum = m.sum()
		p.identities = m
	} else {
		// A suffix cannot recover a lost complete-history maximum. A new
		// projection's from-zero replay can; until then use original scans.
		p.identities = identityMaxima{}
	}
	if g != nil && g.kind != "" {
		p.setContextAssociation(scopeKey{g.ids.agent, g.ids.context}, uuid.UUID{}, through)
	}
	if scoped != nil && scoped.task != nil && scoped.task.Assignment != nil {
		binding := scoped.task.Assignment.Assignee
		p.setContextAssociation(scopeKey{binding.AgentID, binding.ContextID}, scoped.task.TaskID, through)
	}
}

const (
	historyCommand byte = iota + 1
	historyGrant
	historyTask
	historyWork
	historyReview
	historyAssignment
	historySource
	historyWorkspace
	historyCheckpoint

	historyEntryLimit = 256
	historyByteLimit  = 8 << 20
	// Reserve the token class's maximum charge so neither class ever has to
	// evict the other to stay inside the shared byte bound.
	historyPayloadByteLimit = historyByteLimit - historyEntryLimit*384
)

type historyKey struct {
	kind        byte
	id, context uuid.UUID
	sequence    uint64
}

// Encoded metadata and copied opaque Reader checkpoints are retained.
// A selected record never keeps its reader's entire commit backing buffer alive.
type historyEntry struct {
	key                      historyKey
	from, after, first, last uint64
	task                     uuid.UUID
	found                    bool
	data                     []byte
	checkpoint               *ledger.ReadCheckpoint
	checksum                 uint32
}

func (e historyEntry) retainedCharge() int {
	charge := len(e.data) + 128
	if e.checkpoint != nil {
		charge += 256
	}
	return charge
}

func (e historyEntry) validCheckpointWrapper() bool {
	if e.key.kind != historyCheckpoint {
		return e.checkpoint == nil
	}
	return e.from > 0 && e.key == (historyKey{kind: historyCheckpoint, sequence: e.from}) && e.checkpoint != nil &&
		len(e.data) == 0 && e.found && e.after == 0 && e.first == 0 &&
		e.last == 0 && e.task == (uuid.UUID{})
}

func (e historyEntry) sum() uint32 {
	var metadata [91]byte
	metadata[0] = e.key.kind
	copy(metadata[1:17], e.key.id[:])
	copy(metadata[17:33], e.key.context[:])
	binary.LittleEndian.PutUint64(metadata[33:41], e.key.sequence)
	binary.LittleEndian.PutUint64(metadata[41:49], e.from)
	binary.LittleEndian.PutUint64(metadata[49:57], e.after)
	binary.LittleEndian.PutUint64(metadata[57:65], e.first)
	binary.LittleEndian.PutUint64(metadata[65:73], e.last)
	copy(metadata[73:89], e.task[:])
	if e.found {
		metadata[89] = 1
	}
	if e.checkpoint != nil {
		metadata[90] = 1
	}
	return crc32.Update(crc32.ChecksumIEEE(metadata[:]), crc32.IEEETable, e.data)
}

func historyCoverageSum(through uint64) uint32 {
	var data [8]byte
	binary.LittleEndian.PutUint64(data[:], through)
	return crc32.ChecksumIEEE(data[:])
}

// The instance-private payload and token LRUs share this mutex and byte charge.
// The mutex never spans I/O or acquisition of Service.mu. Projection callers
// take Service.mu first; unlocked readers touch only this mutex.
type historyIndex struct {
	mu         sync.Mutex
	through    uint64
	checksum   uint32
	entries    map[historyKey]*list.Element
	lru        list.List
	tokens     list.List
	bytes      int
	disabled   bool
	generation uint64
	directory  commandDirectory
}

func newHistoryIndex() *historyIndex {
	h := &historyIndex{checksum: historyCoverageSum(0), entries: make(map[historyKey]*list.Element)}
	h.directory = newCommandDirectory(0)
	return h
}

func (h *historyIndex) clearLocked() {
	clear(h.entries)
	h.lru.Init()
	h.tokens.Init()
	h.bytes = 0
}

func (h *historyIndex) removeLocked(key historyKey) {
	if node := h.entries[key]; node != nil {
		h.bytes -= node.Value.(*historyEntry).retainedCharge()
		delete(h.entries, key)
		h.entryLRU(key.kind).Remove(node)
	}
}

func (h *historyIndex) entryLRU(kind byte) *list.List {
	if kind == historyCheckpoint {
		return &h.tokens
	}
	return &h.lru
}

func (h *historyIndex) discard(key historyKey) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.removeLocked(key)
	h.mu.Unlock()
}

func (h *historyIndex) close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.clearLocked()
	h.directory = commandDirectory{}
	h.generation++
	h.disabled = true
	h.mu.Unlock()
}

// directoryState is sampled while Service.mu is held. The index mutex is
// released before any caller starts I/O or drops Service.mu.
func (h *historyIndex) directoryState(through uint64) (generation uint64, rebuild bool) {
	if h == nil {
		return 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.generation, !h.disabled && (h.through != through ||
		h.checksum != historyCoverageSum(h.through) ||
		!h.directory.valid(h.generation) || h.directory.through != through)
}

func (h *historyIndex) installDirectory(directory commandDirectory, through, generation uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.disabled || h.generation != generation || directory.through != through ||
		!directory.valid(directory.generation) {
		return
	}
	// Keep previously verified tokens; the invalid window published none.
	for key := range h.entries {
		if key.kind != historyCheckpoint {
			h.removeLocked(key)
		}
	}
	h.through, h.checksum = through, historyCoverageSum(through)
	h.generation++
	directory.generation = h.generation
	directory.checksum = directory.sum()
	h.directory = directory
}

func (h *historyIndex) get(key historyKey, after, through uint64) (historyEntry, bool) {
	if h == nil {
		return historyEntry{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.disabled || h.checksum != historyCoverageSum(h.through) {
		return historyEntry{}, false
	}
	node := h.entries[key]
	if node == nil {
		return historyEntry{}, false
	}
	e := node.Value.(*historyEntry)
	if e.key != key || e.checksum != e.sum() || !e.validCheckpointWrapper() || e.from > h.through || !e.found && len(e.data) != 0 {
		h.removeLocked(key)
		return historyEntry{}, false
	}
	if key.kind == historyCheckpoint {
		if e.from != through {
			return historyEntry{}, false
		}
	} else if key.kind == historySource {
		if !e.found || e.first == 0 || e.first > key.sequence || key.sequence > e.last || e.last > through || through > h.through {
			return historyEntry{}, false
		}
	} else if key.kind == historyCommand && e.found {
		if e.first == 0 || e.first <= after || e.first > e.last || e.last > through || through > h.through {
			return historyEntry{}, false
		}
	} else {
		// Only the cold search's exact boundary and the current accepted
		// boundary are known complete; an arbitrary intermediate integer is
		// not a reader cursor. A tail answer also retains its own lower bound.
		if e.from > through || through > h.through || through != e.from && through != h.through || e.after != after {
			return historyEntry{}, false
		}
		if key.kind == historyCommand && (after > through || e.found && (e.first <= after || e.first > e.last || e.last > e.from)) {
			h.removeLocked(key)
			return historyEntry{}, false
		}
	}
	out := *e
	out.data = bytes.Clone(e.data)
	if e.checkpoint != nil {
		checkpoint := *e.checkpoint
		out.checkpoint = &checkpoint
	}
	h.entryLRU(key.kind).MoveToFront(node)
	return out, true
}

func (h *historyIndex) put(e historyEntry) {
	if h == nil || !e.validCheckpointWrapper() || e.retainedCharge() > historyPayloadByteLimit {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.disabled || h.checksum != historyCoverageSum(h.through) {
		return
	}
	if e.key.kind == historyCheckpoint {
		if !h.directory.valid(h.generation) || e.from > h.directory.through {
			return
		}
		if boundary, known := h.directory.boundary(e.from); !known || !boundary {
			return
		}
	} else if e.key.kind == historySource {
		if !e.found || e.first == 0 || e.last < e.first || e.last > e.from || e.from > h.through {
			return
		}
	} else if e.from != h.through {
		// A late mutable, negative or command search must not undo a
		// winner's invalidation. Its caller still performs the tail recheck.
		return
	}
	if h.entries == nil {
		h.entries = make(map[historyKey]*list.Element)
	}
	h.removeLocked(e.key)
	lru := h.entryLRU(e.key.kind)
	for lru.Len() >= historyEntryLimit || e.key.kind != historyCheckpoint && h.bytes-h.tokens.Len()*384+e.retainedCharge() > historyPayloadByteLimit {
		h.removeLocked(lru.Back().Value.(*historyEntry).key)
	}
	data := make([]byte, len(e.data))
	copy(data, e.data)
	e.data = data
	if e.checkpoint != nil {
		checkpoint := *e.checkpoint
		e.checkpoint = &checkpoint
	}
	e.checksum = e.sum()
	h.entries[e.key] = lru.PushFront(&e)
	h.bytes += e.retainedCharge()
}

func (h *historyIndex) checkpoint(after uint64) *ledger.ReadCheckpoint {
	e, ok := h.get(historyKey{kind: historyCheckpoint, sequence: after}, 0, after)
	if !ok {
		return nil
	}
	return e.checkpoint
}

func (h *historyIndex) putCheckpoint(after uint64, checkpoint *ledger.ReadCheckpoint) {
	if checkpoint == nil {
		return
	}
	h.put(historyEntry{key: historyKey{kind: historyCheckpoint, sequence: after}, from: after, found: true, checkpoint: checkpoint})
}

// Accepted effects invalidate answers; they do not reduce historical state a
// second time. A bounded review/assignment scan replaces any reverse index.
// Call before publishing the projection cursor on BOTH publication paths.
func (h *historyIndex) advance(after uint64, commit ledger.Commit) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.checksum != historyCoverageSum(h.through) || h.through != after {
		h.clearLocked()
		h.directory = commandDirectory{}
	}
	h.generation++
	h.directory.advance(commit, h.generation)
	invalidateTask := func(id uuid.UUID) {
		h.removeLocked(historyKey{kind: historyTask, id: id})
		for key, node := range h.entries {
			if key.kind == historyReview && node.Value.(*historyEntry).task == id {
				h.removeLocked(key)
			}
		}
	}
	for _, record := range commit.Records {
		draft := record.Draft
		var err error
		switch draft.Type {
		case ledger.TypeCommand:
			var p ledger.Command
			p, err = ledger.DecodeCommand(draft.Payload)
			h.removeLocked(historyKey{kind: historyCommand, id: p.CommandID})
		case ledger.TypeWorkspaceRegistered:
			var p ledger.WorkspaceRegistered
			p, err = ledger.DecodeWorkspaceRegistered(draft.Payload)
			h.removeLocked(historyKey{kind: historyWorkspace, id: p.WorkspaceID})
		case ledger.TypeRuntimeGrantIssued:
			var grant grantState
			grant, err = decodeGrantDefinition(draft.TypeVersion, draft.Payload)
			h.removeLocked(historyKey{kind: historyGrant, id: grant.id()})
		case ledger.TypeRuntimeGrantRevoked:
			var masks []ledger.ToolRightsMask
			masks, err = decodeGrantMasks(draft)
			for _, mask := range masks {
				h.removeLocked(historyKey{kind: historyGrant, id: mask.GrantID})
			}
		case ledger.TypeRuntimeTaskChanged:
			var p ledger.RuntimeTaskChanged
			p, err = ledger.DecodeRuntimeTaskChanged(draft.Payload)
			invalidateTask(p.TaskID)
			if p.Assignment != nil {
				for key := range h.entries {
					if key.kind == historyAssignment && (key.id == p.Assignment.AssignmentID || key.context == p.Assignment.Assignee.ContextID) {
						h.removeLocked(key)
					}
				}
			}
		case ledger.TypeRuntimeWorkAdmitted:
			var p ledger.RuntimeWorkAdmitted
			p, err = ledger.DecodeRuntimeWorkAdmitted(draft.Payload)
			h.removeLocked(historyKey{kind: historyWork, id: p.WorkID})
		case ledger.TypeRuntimeWorkDispatched:
			var p ledger.RuntimeWorkDispatched
			p, err = ledger.DecodeRuntimeWorkDispatched(draft.Payload)
			h.removeLocked(historyKey{kind: historyWork, id: p.WorkID})
		case ledger.TypeRuntimeWorkEnded:
			var p ledger.RuntimeWorkEnded
			p, err = ledger.DecodeRuntimeWorkEnded(draft.Payload)
			h.removeLocked(historyKey{kind: historyWork, id: p.WorkID})
		case ledger.TypeRuntimeReviewRequested:
			var p ledger.RuntimeReviewRequested
			p, err = ledger.DecodeRuntimeReviewRequested(draft.Payload)
			h.removeLocked(historyKey{kind: historyReview, id: p.RequestID})
			h.removeLocked(historyKey{kind: historyReview, id: p.ReplacesRequestID})
		case ledger.TypeRuntimeReviewResult:
			var p ledger.RuntimeReviewResult
			p, err = ledger.DecodeRuntimeReviewResult(draft.Payload)
			h.removeLocked(historyKey{kind: historyReview, id: p.RequestID})
			if p.Verdict != "reject" {
				invalidateTask(p.Binding.TaskID)
			}
		}
		if err != nil {
			// Acceleration cannot add a new refusal to the authoritative
			// reducer. Losing the whole LRU is the conservative fallback.
			h.clearLocked()
		}
	}
	h.through, h.checksum = commit.Last, historyCoverageSum(commit.Last)
}

// These wrappers add only state/sequence scalars to existing payload codecs.
// No task, grant, work or review payload schema is duplicated here.
type historyGrantValue struct {
	Version    int
	Definition json.RawMessage
	Taken      []string
	Issuer     string
	Origin     ledger.Origin
	Revoked    bool
	Sequence   uint64
}

func (g grantState) historyValue() (historyGrantValue, error) {
	v := historyGrantValue{Version: 1, Issuer: g.issuer, Origin: g.origin, Revoked: g.revoked, Sequence: g.sequence, Taken: g.taken}
	var err error
	if g.agentGrant != nil {
		v.Version = 2
		v.Definition, err = g.agentGrant.Encode()
	} else {
		v.Definition, err = g.definition.Encode()
	}
	return v, err
}

func (v historyGrantValue) grant() (grantState, error) {
	g, err := decodeGrantDefinition(v.Version, v.Definition)
	g.issuer, g.origin, g.revoked, g.sequence, g.taken = v.Issuer, v.Origin, v.Revoked, v.Sequence, v.Taken
	return g, err
}

type historyTaskValue struct {
	Record                        json.RawMessage
	Sequence, DescriptionSequence uint64
}
type historyWorkValue struct {
	Admission                   json.RawMessage
	Origin                      ledger.Origin
	Turn                        uuid.UUID
	Version                     int64
	Dispatched, Ended, Released bool
	Outcome                     string
	Sequence                    uint64
	Receipt                     historyScopedReceipt
}

// Cached and read-set answers must survive encoding/json in both directions.
// Contract types that do not are kept out of them: Digest encodes as text and
// cannot decode it, and Resource, SubjectRef, DeclarationConsumer and
// PrivateWriteArguments have wire marshalers without matching unmarshalers.
// A contract payload crosses as its encoded bytes and returns through its
// frozen Decode function. Cache-private shapes keep the in-memory member names
// and carry each digest as historyDigest text in an outer field that shadows
// the embedded one, so the stored bytes stay the hex text Digest writes.
type historyDigest ledger.Digest

func (d historyDigest) MarshalText() ([]byte, error) { return ledger.Digest(d).MarshalText() }

// UnmarshalText applies ParseDigest's rule; only 64 zeros give the zero digest,
// which each getter refuses except in a non-artifact receipt target.
func (d *historyDigest) UnmarshalText(text []byte) error {
	v, err := ledger.ParseDigest(string(text))
	if err != nil && string(text) == (ledger.Digest{}).String() {
		v, err = ledger.Digest{}, nil
	}
	*d = historyDigest(v)
	return err
}

type historyResourceFields ledger.Resource
type historyArtifact struct {
	ledger.ArtifactRef
	SHA256 historyDigest `json:"sha256"`
}
type historyResource struct {
	historyResourceFields
	Artifact historyArtifact
}
type historyScopedReceipt struct {
	ScopedReceipt
	SubmissionSHA256 historyDigest
	Target           historyResource
}

func historyReceipt(r ScopedReceipt) historyScopedReceipt {
	t := r.Target
	return historyScopedReceipt{r, historyDigest(r.SubmissionSHA256), historyResource{historyResourceFields(t), historyArtifact{t.Artifact, historyDigest(t.Artifact.SHA256)}}}
}

func (v historyScopedReceipt) receipt() ScopedReceipt {
	r := v.ScopedReceipt
	r.SubmissionSHA256 = ledger.Digest(v.SubmissionSHA256)
	r.Target = ledger.Resource(v.Target.historyResourceFields)
	r.Target.Artifact = v.Target.Artifact.ArtifactRef
	r.Target.Artifact.SHA256 = ledger.Digest(v.Target.Artifact.SHA256)
	return r
}

// cachedReceiptDigests is the zero side of the digest rule for a cached receipt.
func cachedReceiptDigests(r ScopedReceipt) bool {
	return r.SubmissionSHA256 != (ledger.Digest{}) && (r.Target.Kind != "artifact" || r.Target.Artifact.SHA256 != (ledger.Digest{}))
}

type historyReviewValue struct {
	Request                  json.RawMessage
	Result                   json.RawMessage `json:",omitempty"`
	State                    string
	SupersededBy             uuid.UUID
	Sequence, ResultSequence uint64
}

func (h *historyIndex) grant(id uuid.UUID, through uint64) (grantState, bool, bool) {
	key := historyKey{kind: historyGrant, id: id}
	e, hit := h.get(key, 0, through)
	if !hit {
		return grantState{}, false, false
	}
	if !e.found && len(e.data) == 0 {
		return grantState{}, false, true
	}
	var v historyGrantValue
	if json.Unmarshal(e.data, &v) == nil && v.Sequence > 0 && v.Sequence <= e.from {
		g, err := v.grant()
		if err == nil && g.id() == id && (v.Issuer == "owner" || v.Issuer == "agent") && validID(v.Origin.AgentID) && validID(v.Origin.SessionID) && validID(v.Origin.ContextID) {
			return g, true, true
		}
	}
	h.discard(key)
	return grantState{}, false, false
}

func (h *historyIndex) putGrant(id uuid.UUID, through uint64, state grantState, found bool) {
	e := historyEntry{key: historyKey{kind: historyGrant, id: id}, from: through, found: found}
	if found {
		value, err := state.historyValue()
		if err != nil {
			return
		}
		e.data, err = json.Marshal(value)
		if err != nil {
			return
		}
	}
	h.put(e)
}

func (h *historyIndex) task(id uuid.UUID, through uint64) (scopedTaskState, bool, bool) {
	key := historyKey{kind: historyTask, id: id}
	e, hit := h.get(key, 0, through)
	if !hit {
		return scopedTaskState{}, false, false
	}
	if !e.found && len(e.data) == 0 {
		return scopedTaskState{}, false, true
	}
	var v historyTaskValue
	if json.Unmarshal(e.data, &v) == nil && v.DescriptionSequence > 0 && v.DescriptionSequence <= v.Sequence && v.Sequence <= e.from {
		p, err := ledger.DecodeRuntimeTaskChanged(v.Record)
		if err == nil && p.TaskID == id {
			return scopedTaskState{record: p, sequence: v.Sequence, descriptionSequence: v.DescriptionSequence}, true, true
		}
	}
	h.discard(key)
	return scopedTaskState{}, false, false
}

func (h *historyIndex) putTask(id uuid.UUID, through uint64, state scopedTaskState, found bool) {
	e := historyEntry{key: historyKey{kind: historyTask, id: id}, from: through, found: found}
	if found {
		payload, err := state.record.Encode()
		if err != nil {
			return
		}
		e.data, err = json.Marshal(historyTaskValue{payload, state.sequence, state.descriptionSequence})
		if err != nil {
			return
		}
	}
	h.put(e)
}

func (h *historyIndex) work(id uuid.UUID, through uint64) (scopedWorkState, bool, bool) {
	key := historyKey{kind: historyWork, id: id}
	e, hit := h.get(key, 0, through)
	if !hit {
		return scopedWorkState{}, false, false
	}
	if !e.found && len(e.data) == 0 {
		return scopedWorkState{}, false, true
	}
	var v historyWorkValue
	if json.Unmarshal(e.data, &v) == nil && v.Sequence > 0 && v.Sequence <= e.from && v.Version > 0 && v.Receipt.Sequence > 0 && v.Receipt.Sequence <= e.from && v.Receipt.WorkID == id {
		p, err := ledger.DecodeRuntimeWorkAdmitted(v.Admission)
		receipt := v.Receipt.receipt()
		if err == nil && p.WorkID == id && v.Version >= p.Version && validID(v.Origin.AgentID) && validID(v.Origin.SessionID) && validID(v.Origin.ContextID) && cachedReceiptDigests(receipt) {
			return scopedWorkState{admission: p, origin: v.Origin, turn: v.Turn, version: v.Version, dispatched: v.Dispatched, ended: v.Ended, released: v.Released, outcome: v.Outcome, sequence: v.Sequence, receipt: receipt}, true, true
		}
	}
	h.discard(key)
	return scopedWorkState{}, false, false
}

func (h *historyIndex) putWork(id uuid.UUID, through uint64, state scopedWorkState, found bool) {
	e := historyEntry{key: historyKey{kind: historyWork, id: id}, from: through, found: found}
	if found {
		payload, err := state.admission.Encode()
		if err != nil {
			return
		}
		e.data, err = json.Marshal(historyWorkValue{payload, state.origin, state.turn, state.version, state.dispatched, state.ended, state.released, state.outcome, state.sequence, historyReceipt(state.receipt)})
		if err != nil {
			return
		}
	}
	h.put(e)
}

func (h *historyIndex) review(id uuid.UUID, through uint64) (reviewSlot, bool, bool) {
	key := historyKey{kind: historyReview, id: id}
	e, hit := h.get(key, 0, through)
	if !hit {
		return reviewSlot{}, false, false
	}
	if !e.found && len(e.data) == 0 {
		return reviewSlot{}, false, true
	}
	var v historyReviewValue
	if json.Unmarshal(e.data, &v) == nil && v.Sequence > 0 && v.Sequence <= e.from {
		q, err := ledger.DecodeRuntimeReviewRequested(v.Request)
		if err == nil && q.RequestID == id && q.Binding.TaskID == e.task {
			slot := reviewSlot{id: id, binding: q.Binding, kind: q.Kind, state: v.State, supersededBy: v.SupersededBy, request: q, sequence: v.Sequence, resultSequence: v.ResultSequence}
			if len(v.Result) != 0 {
				result, err := ledger.DecodeRuntimeReviewResult(v.Result)
				if err == nil && result.RequestID == id && result.RequestSequence == int64(v.Sequence) && v.ResultSequence > v.Sequence && v.ResultSequence <= e.from && matchReviewBinding(result.Binding, q.Binding) == nil && v.State == reviewOutcome(result.Verdict) {
					slot.result = &result
					return slot, true, true
				}
			} else if v.ResultSequence == 0 && (v.State == "pending" && v.SupersededBy == (uuid.UUID{}) || v.State == "stale" && v.SupersededBy == (uuid.UUID{}) || v.State == "superseded" && validID(v.SupersededBy)) {
				return slot, true, true
			}
		}
	}
	h.discard(key)
	return reviewSlot{}, false, false
}

func (h *historyIndex) putReview(id uuid.UUID, through uint64, slot reviewSlot, found bool) {
	e := historyEntry{key: historyKey{kind: historyReview, id: id}, from: through, found: found}
	if found {
		request, err := slot.request.Encode()
		if err != nil {
			return
		}
		v := historyReviewValue{Request: request, State: slot.state, SupersededBy: slot.supersededBy, Sequence: slot.sequence, ResultSequence: slot.resultSequence}
		if slot.result != nil {
			v.Result, err = slot.result.Encode()
			if err != nil {
				return
			}
		}
		e.data, err = json.Marshal(v)
		if err != nil {
			return
		}
		e.task = slot.binding.TaskID
	}
	h.put(e)
}

// Drafts keep their in-memory member names; body_refs are historyDigest text.
type historyDraft struct {
	ledger.Draft
	BodyRefs []historyDigest
}
type historyCommandValue struct {
	Command json.RawMessage
	Drafts  []historyDraft
}

func historyDrafts(d []ledger.Draft) []historyDraft {
	out := make([]historyDraft, len(d))
	for i, draft := range d {
		out[i].Draft = draft
		if draft.BodyRefs != nil {
			out[i].BodyRefs = make([]historyDigest, len(draft.BodyRefs))
			for j, ref := range draft.BodyRefs {
				out[i].BodyRefs[j] = historyDigest(ref)
			}
		}
	}
	return out
}

// drafts reports false for a zero body ref, which no record may carry.
func (v historyCommandValue) drafts() ([]ledger.Draft, bool) {
	out := make([]ledger.Draft, len(v.Drafts))
	for i, draft := range v.Drafts {
		out[i] = draft.Draft
		if draft.BodyRefs != nil {
			out[i].BodyRefs = make([]ledger.Digest, len(draft.BodyRefs))
			for j, ref := range draft.BodyRefs {
				if ref == (historyDigest{}) {
					return nil, false
				}
				out[i].BodyRefs[j] = ledger.Digest(ref)
			}
		}
	}
	return out, true
}

func (h *historyIndex) command(id uuid.UUID, after, through uint64) (commandMatch, bool) {
	key := historyKey{kind: historyCommand, id: id}
	e, hit := h.get(key, after, through)
	if !hit {
		return commandMatch{}, false
	}
	if !e.found {
		return commandMatch{}, true
	}
	var v historyCommandValue
	if json.Unmarshal(e.data, &v) == nil {
		command, err := ledger.DecodeCommand(v.Command)
		if err == nil && command.CommandID == id {
			if len(v.Drafts) == 0 {
				return commandMatch{found: true, command: command}, true
			}
			drafts, valid := v.drafts()
			if valid && uint64(len(drafts)) == e.last-e.first+1 {
				g, scoped, review, paid, registration, loop, continuation, eligibility, err := decodeFamily(drafts, e.first)
				service, serviceErr := decodeServiceFamily(drafts, e.first)
				if serviceErr != nil {
					err = serviceErr
				}
				launcher, launcherErr := decodeLauncherFamily(drafts, e.first)
				if launcherErr != nil {
					err = launcherErr
				}
				validation, validationErr := decodeValidationFamily(drafts, e.first)
				if validationErr != nil {
					err = validationErr
				}
				midturn, midturnErr := decodeMidTurnFamily(drafts, e.first)
				if midturnErr != nil {
					err = midturnErr
				}
				promotion, promotionErr := decodePromotionFamily(drafts, e.first)
				if promotionErr != nil {
					err = promotionErr
				}
				taskList, taskListErr := decodeTaskListFamily(drafts, e.first)
				if taskListErr != nil {
					err = taskListErr
				}
				rights, rightsErr := decodeToolRightsFamily(drafts, e.first)
				if rightsErr != nil {
					err = rightsErr
				}
				folder, folderErr := decodeFolderFamily(drafts, e.first)
				if folderErr != nil {
					err = folderErr
				}
				online, onlineErr := decodeOnlineFamily(drafts, e.first)
				if onlineErr != nil {
					err = onlineErr
				}
				sandbox, commandErr := decodeCommandFamily(drafts, e.first)
				if commandErr != nil {
					err = commandErr
				}
				occurrences := 0
				for _, draft := range drafts {
					if draft.Type == ledger.TypeCommand {
						c, decodeErr := ledger.DecodeCommand(draft.Payload)
						if decodeErr != nil {
							err = decodeErr
						} else if c.CommandID == id && c == command {
							occurrences++
						}
					}
				}
				if err == nil && occurrences == 1 && (g != nil || scoped != nil || review != nil || paid != nil || registration != nil || loop != nil || continuation != nil || eligibility != nil || service != nil || launcher != nil || validation != nil || midturn != nil || promotion != nil || taskList != nil || rights != nil || folder != nil || sandbox != nil || online != nil) {
					return commandMatch{found: true, command: command, group: g, scoped: scoped, review: review, paid: paid, registration: registration, loop: loop, continuation: continuation, eligibility: eligibility, service: service, launcher: launcher, validation: validation, midturn: midturn, promotion: promotion, taskList: taskList, rights: rights, folder: folder, sandbox: sandbox, online: online}, true
				}
			}
		}
	}
	h.discard(key)
	return commandMatch{}, false
}

func (h *historyIndex) putCommand(id uuid.UUID, after, through uint64, match commandMatch, commit ledger.Commit) {
	e := historyEntry{key: historyKey{kind: historyCommand, id: id}, from: through, after: after, found: match.found}
	if match.found {
		command, err := match.command.Encode()
		if err != nil {
			return
		}
		v := historyCommandValue{Command: command}
		// Unconsumed families need only the F0 identity, not arbitrary
		// payloads that this service neither interprets nor retains.
		if match.group != nil || match.scoped != nil || match.review != nil || match.paid != nil || match.registration != nil || match.loop != nil || match.continuation != nil || match.eligibility != nil || match.service != nil || match.launcher != nil || match.validation != nil || match.midturn != nil || match.promotion != nil || match.taskList != nil || match.rights != nil || match.folder != nil || match.sandbox != nil || match.online != nil {
			v.Drafts = historyDrafts(draftsOf(commit))
		}
		e.first, e.last = commit.First, commit.Last
		e.data, err = json.Marshal(v)
		if err != nil {
			return
		}
	}
	h.put(e)
}

type historySourceValue struct {
	Record   ledger.Record
	Payload  []byte
	BodyRefs []string
}

func (h *historyIndex) source(sequence int64, through uint64, colony uuid.UUID) (ledger.Record, bool) {
	record, hit := h.acceptedRecord(sequence, through, colony)
	if !hit || len(record.BodyRefs) != 0 {
		return record, hit
	}
	switch record.Type {
	case ledger.TypePrivateRevision, ledger.TypePrivateScopedRevision, ledger.TypePrivateTurnRevision:
		return record, true
	}
	// Pending children and file tool results also cite bodyless records.
	// Only these checked v1 witnesses qualify, not every cached member.
	if record.TypeVersion != 1 {
		return ledger.Record{}, false
	}
	var err error
	switch record.Type {
	case ledger.TypeRuntimeToolStarted:
		_, err = ledger.DecodeRuntimeToolStarted(record.Payload)
	case ledger.TypeRuntimePaidReserved:
		_, err = ledger.DecodeRuntimePaidReserved(record.Payload)
	case ledger.TypeRuntimeWorkAdmitted:
		_, err = ledger.DecodeRuntimeWorkAdmitted(record.Payload)
	case ledger.TypeRuntimeScopedReceipt:
		_, err = ledger.DecodeRuntimeScopedReceipt(record.Payload)
	case ledger.TypeRuntimeOnlineServiceChanged, ledger.TypeRuntimeOnlineActionRequested, ledger.TypeRuntimeOnlineActionEnded:
		_, err = decodeOnlineEffect(record.Type, record.Payload)
	case ledger.TypeRuntimeCommandRequested:
		_, err = ledger.DecodeRuntimeCommandRequested(record.Payload)
	case ledger.TypeRuntimeCommandReturning:
		_, err = ledger.DecodeRuntimeCommandReturning(record.Payload)
	case ledger.TypeRuntimeCommandEnded:
		_, err = ledger.DecodeRuntimeCommandEnded(record.Payload)
	case ledger.TypeRuntimeFolderChangeIntended:
		_, err = ledger.DecodeRuntimeFolderChangeIntended(record.Payload)
	case ledger.TypeRuntimeFolderChangeResult:
		_, err = ledger.DecodeRuntimeFolderChangeResult(record.Payload)
	default:
		return ledger.Record{}, false
	}
	if err != nil {
		h.discard(historyKey{kind: historySource, sequence: uint64(sequence)})
		return ledger.Record{}, false
	}
	return record, true
}

func (h *historyIndex) acceptedRecord(sequence int64, through uint64, colony uuid.UUID) (ledger.Record, bool) {
	key := historyKey{kind: historySource, sequence: uint64(sequence)}
	e, hit := h.get(key, 0, through)
	if !hit {
		return ledger.Record{}, false
	}
	var value historySourceValue
	err := json.Unmarshal(e.data, &value)
	record := value.Record
	record.Payload = value.Payload
	if err == nil && value.BodyRefs != nil {
		record.BodyRefs = make([]ledger.Digest, len(value.BodyRefs))
		for i, text := range value.BodyRefs {
			record.BodyRefs[i], err = ledger.ParseDigest(text)
			if err != nil {
				break
			}
		}
	}
	if err == nil && record.Seq == uint64(sequence) && record.ColonyID == colony && record.CommitCount > 0 && record.CommitIndex >= 0 && record.CommitIndex < record.CommitCount && uint64(record.CommitCount) == e.last-e.first+1 && uint64(record.CommitIndex) == record.Seq-e.first && validID(record.CommitID) && json.Valid(record.Payload) && json.Valid(record.JSON) {
		sum := ledger.Digest(sha256.Sum256(record.JSON))
		var err error
		switch record.Type {
		case ledger.TypePrivateRevision, ledger.TypePrivateScopedRevision, ledger.TypePrivateTurnRevision:
			_, err = privateRevisionRecord(record)
		case ledger.TypeRuntimeTaskChanged:
			_, err = ledger.DecodeRuntimeTaskChanged(record.Payload)
		}
		if err == nil && record.Hash == sum.String() {
			return record, true
		}
	}
	h.discard(key)
	return ledger.Record{}, false
}

func (h *historyIndex) putSource(record ledger.Record, first, last, through uint64) {
	// Only interpreted ledger metadata is eligible, never arbitrary unknown
	// payloads or any object/body bytes. The authoritative reader still
	// supplies all other source types without caching them.
	if _, known := privateConsumption()[record.Type]; !known {
		return
	}
	// Preserve the original payload spelling rather than remarshal a
	// RawMessage (which may rewrite escaping). Both byte copies are charged.
	payload := record.Payload
	record.Payload = nil
	// Digests marshal as text but need explicit parsing on decode.
	var bodyRefs []string
	if record.BodyRefs != nil {
		bodyRefs = make([]string, len(record.BodyRefs))
		for i, digest := range record.BodyRefs {
			bodyRefs[i] = digest.String()
		}
	}
	record.BodyRefs = nil
	data, err := json.Marshal(historySourceValue{Record: record, Payload: payload, BodyRefs: bodyRefs})
	if err == nil {
		h.put(historyEntry{key: historyKey{kind: historySource, sequence: record.Seq}, from: through, first: first, last: last, found: true, data: data})
	}
}

// warmSources runs after acceptance and coverage publication, with no history
// mutex held. putSource copies only eligible metadata into the same bounded LRU.
func (h *historyIndex) warmSources(commit ledger.Commit) {
	if h == nil {
		return
	}
	for _, record := range commit.Records {
		h.putSource(record, commit.First, commit.Last, commit.Last)
	}
}

const (
	directoryCommand byte = iota + 1
	directoryTurnBound
	directoryTurnResult
	directoryToolStart
	directoryToolResult
	directoryRefusedEffect
	directoryPaid
	directoryRoute
	directoryTurn
	directoryTurnStatus
	directoryContinuation
	directoryPromisedCommand
	directoryEligibility
	// One occurrence per changed slot. Retain positions, revisions, digests
	// and sizes, never private text. The link identifies the bound session.
	directoryPrivateChange
	directoryFolderIntent
	directoryFolderResult
	directoryCommandRequest
	directoryCommandProgress
	directoryOnlineChange
	directoryOnlineRequest
	directoryOnlineEnd
	directoryWorkspace
	// Key by source sequence. The link names the creation command; retain
	// only the description digest and byte count, never the body.
	directoryTaskDescription
)

type directoryKey struct {
	kind    byte
	id      uuid.UUID
	version int64
}

func privateRevisionRecord(r ledger.Record) (ledger.PrivateRevision, error) {
	switch r.Type {
	case ledger.TypePrivateRevision:
		return ledger.DecodePrivateRevision(r.Payload)
	case ledger.TypePrivateScopedRevision:
		v, err := ledger.DecodePrivateScopedRevision(r.Payload)
		return ledger.PrivateRevision(v), err
	case ledger.TypePrivateTurnRevision:
		v, err := ledger.DecodePrivateTurnRevision(r.Payload)
		return ledger.PrivateRevision(v), err
	default:
		return ledger.PrivateRevision{}, ErrInvalid
	}
}

// A slot selector uses the version field. Agent and context namespaces must
// stay distinct even when their UUIDs (and slot names) coincide.
func privateChangeKey(agent, context uuid.UUID, scope, slot string) directoryKey {
	id := context
	if scope == "agent" {
		id = agent
	}
	for i, pair := range [...][2]string{
		{"agent", "instructions"}, {"agent", "memory"},
		{"context", "continuation"}, {"context", "handoff"}, {"context", "memory"}, {"context", "transcript"},
	} {
		if pair == [2]string{scope, slot} {
			return directoryKey{kind: directoryPrivateChange, id: id, version: int64(i + 1)}
		}
	}
	return directoryKey{}
}

// Rows charge 96 bytes; map buckets, slice headers and spare capacity are
// additional container space.
type directoryRow struct {
	sequence, first, last  uint64
	digest                 ledger.Digest
	link                   uuid.UUID
	linkSequence, boundary uint64
	size, checksum         uint32
}

func (r directoryRow) sum(key directoryKey) uint32 {
	var data [117]byte
	data[0] = key.kind
	copy(data[1:17], key.id[:])
	binary.LittleEndian.PutUint64(data[17:25], uint64(key.version))
	binary.LittleEndian.PutUint64(data[25:33], r.sequence)
	binary.LittleEndian.PutUint64(data[33:41], r.first)
	binary.LittleEndian.PutUint64(data[41:49], r.last)
	copy(data[49:81], r.digest[:])
	copy(data[81:97], r.link[:])
	binary.LittleEndian.PutUint64(data[97:105], r.linkSequence)
	binary.LittleEndian.PutUint64(data[105:113], r.boundary)
	binary.LittleEndian.PutUint32(data[113:], r.size)
	return crc32.ChecksumIEEE(data[:])
}

type directoryRows struct {
	rows  []directoryRow
	count int
}

// The genesis boundary is implicit. Each complete commit charges 24 bytes.
type directoryBoundary struct {
	first, last uint64
	checksum    uint32
}

func (b directoryBoundary) sum() uint32 {
	var data [16]byte
	binary.LittleEndian.PutUint64(data[:8], b.first)
	binary.LittleEndian.PutUint64(data[8:], b.last)
	return crc32.ChecksumIEEE(data[:])
}

type commandDirectory struct {
	known               bool
	through, generation uint64
	rows                map[directoryKey]directoryRows
	boundaries          []directoryBoundary
	rowCount, keyCount  int
	boundaryCount       int
	chargedBytes        int // Excludes map/slice/container overhead and the LRU.
	checksum            uint32
	files               map[uint64]fileFact
	fileBytes           int
	fileFloor           uint64
}

func newCommandDirectory(generation uint64) commandDirectory {
	d := commandDirectory{known: true, generation: generation, rows: make(map[directoryKey]directoryRows)}
	d.checksum = d.sum()
	return d
}

func (d *commandDirectory) sum() uint32 {
	var data [64]byte
	binary.LittleEndian.PutUint64(data[:8], d.through)
	binary.LittleEndian.PutUint64(data[8:16], d.generation)
	binary.LittleEndian.PutUint64(data[16:24], uint64(d.rowCount))
	binary.LittleEndian.PutUint64(data[24:32], uint64(d.keyCount))
	binary.LittleEndian.PutUint64(data[32:40], uint64(d.boundaryCount))
	binary.LittleEndian.PutUint64(data[40:48], uint64(d.chargedBytes))
	binary.LittleEndian.PutUint64(data[48:56], uint64(d.fileBytes))
	binary.LittleEndian.PutUint64(data[56:], d.fileFloor)
	return crc32.ChecksumIEEE(data[:])
}

func (d *commandDirectory) valid(generation uint64) bool {
	if !d.known || d.generation != generation || d.checksum != d.sum() ||
		d.keyCount != len(d.rows) || d.boundaryCount != len(d.boundaries) ||
		d.rowCount < d.keyCount || d.boundaryCount == 0 && d.through != 0 ||
		d.chargedBytes != 96*d.rowCount+24*d.boundaryCount {
		return false
	}
	if len(d.boundaries) != 0 {
		b := d.boundaries[len(d.boundaries)-1]
		return b.first > 0 && b.first <= b.last && b.last == d.through && b.checksum == b.sum()
	}
	return true
}

// boundary checks only the search path, not the entire immutable prefix.
// A damaged boundary is unknown, distinct from a valid partial cursor.
func (d *commandDirectory) boundary(sequence uint64) (bool, bool) {
	if sequence == 0 {
		return true, true
	}
	lo, hi := 0, len(d.boundaries)
	for lo < hi {
		mid := lo + (hi-lo)/2
		b := d.boundaries[mid]
		if b.first == 0 || b.last < b.first || b.checksum != b.sum() ||
			mid == 0 && b.first != 1 || mid > 0 && d.boundaries[mid-1].last+1 != b.first {
			return false, false
		}
		if b.last < sequence {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo < len(d.boundaries) && d.boundaries[lo].last == sequence, true
}

func (d *commandDirectory) add(key directoryKey, row directoryRow) {
	bucket, exists := d.rows[key]
	if !exists {
		d.keyCount++
	}
	row.boundary = uint64(len(d.boundaries))
	row.checksum = row.sum(key)
	bucket.rows = append(bucket.rows, row)
	bucket.count++
	d.rows[key] = bucket
	d.rowCount++
	d.chargedBytes += 96
}

// Called only for an accepted, contiguous commit. Decode failure loses the
// accelerator, never accepted state. Group/authority validation stays upstream.
func (d *commandDirectory) advance(c ledger.Commit, generation uint64) {
	if !d.valid(generation-1) || c.First != d.through+1 || c.Last < c.First || uint64(len(c.Records)) != c.Last-c.First+1 {
		*d = commandDirectory{}
		return
	}
	for _, r := range c.Records {
		row := directoryRow{sequence: r.Seq, first: c.First, last: c.Last}
		var key directoryKey
		var err error
		switch r.Type {
		case ledger.TypeCommand:
			var v ledger.Command
			v, err = ledger.DecodeCommand(r.Payload)
			key = directoryKey{kind: directoryCommand, id: v.CommandID}
			row.digest = v.SubmissionSHA256
		case ledger.TypeWorkspaceRegistered:
			// This family need not be consumed. A malformed registration
			// poisons every workspace search, but not the other directories.
			key = directoryKey{kind: directoryWorkspace}
			if p, decodeErr := ledger.DecodeWorkspaceRegistered(r.Payload); decodeErr == nil {
				key.id = p.WorkspaceID
			}
		case ledger.TypeRuntimeTaskChanged:
			var task ledger.RuntimeTaskChanged
			task, err = ledger.DecodeRuntimeTaskChanged(r.Payload)
			if err == nil && r.TypeVersion == 1 && task.Action == "create" && len(r.BodyRefs) == 1 && r.BodyRefs[0] == task.Description.SHA256 {
				key = directoryKey{kind: directoryTaskDescription, version: int64(r.Seq)}
				row.link, row.digest, row.linkSequence = r.OperationID, task.Description.SHA256, uint64(task.Description.Bytes)
			}
		case ledger.TypePrivateRevision, ledger.TypePrivateScopedRevision, ledger.TypePrivateTurnRevision:
			rev, err := privateRevisionRecord(r)
			if err != nil {
				d.known = false
				return
			}
			change := row
			change.link, change.linkSequence = r.ExecutionSessionID, uint64(rev.Revision)
			for _, slot := range rev.Changes {
				k := privateChangeKey(r.AgentID, r.ContextID, rev.Scope, slot.Slot)
				if k.kind == 0 || slot.Bytes > maxObjectBytes {
					d.known = false
					return
				}
				change.digest, change.size = slot.SHA256, uint32(slot.Bytes)
				d.add(k, change)
			}
		case ledger.TypeRuntimeTurnBound:
			key = directoryKey{kind: directoryTurnBound, id: r.TurnID}
			d.add(directoryKey{kind: directoryTurnStatus, id: r.TurnID}, row)
		case ledger.TypeRuntimeTurnResult:
			key = directoryKey{kind: directoryTurnResult, id: r.TurnID}
			d.add(directoryKey{kind: directoryTurnStatus, id: r.TurnID}, row)
		case ledger.TypeRuntimeContinuationChanged:
			var v ledger.RuntimeContinuationChanged
			v, err = ledger.DecodeRuntimeContinuationChanged(r.Payload)
			key = directoryKey{kind: directoryContinuation, id: r.TurnID}
			d.add(directoryKey{kind: directoryTurnStatus, id: r.TurnID}, row)
			if err == nil {
				// A tool and its native effect can promise the same command.
				// Index the record once per command, not once per child.
				seen := make(map[uuid.UUID]bool, len(v.Pending))
				promised := row
				promised.link = r.TurnID
				for _, pending := range v.Pending {
					id := pending.CommandID
					if id == (uuid.UUID{}) || seen[id] {
						continue
					}
					seen[id] = true
					d.add(directoryKey{kind: directoryPromisedCommand, id: id}, promised)
				}
			}
		case ledger.TypeLauncherCommandBound:
			var v ledger.LauncherCommandBound
			v, err = ledger.DecodeLauncherCommandBound(r.Payload)
			if err == nil {
				key = directoryKey{kind: directoryPromisedCommand, id: v.RequestID}
				if v.NativeAdmissionID != (uuid.UUID{}) {
					d.add(directoryKey{kind: directoryPromisedCommand, id: v.NativeAdmissionID}, row)
				}
			}
		case ledger.TypeRuntimeEligibilityChanged:
			_, err = ledger.DecodeRuntimeEligibilityChanged(r.Payload)
			key = directoryKey{kind: directoryEligibility, id: r.AgentID}
		case ledger.TypeRuntimeOnlineServiceChanged:
			key = directoryKey{kind: directoryOnlineChange, id: r.OperationID}
		case ledger.TypeRuntimeOnlineActionRequested:
			key = directoryKey{kind: directoryOnlineRequest, id: r.OperationID}
		case ledger.TypeRuntimeOnlineActionEnded:
			var v ledger.RuntimeOnlineActionEnded
			v, err = ledger.DecodeRuntimeOnlineActionEnded(r.Payload)
			if err == nil {
				key = directoryKey{kind: directoryOnlineEnd, version: v.Submission.Arguments.(ledger.OnlineEndArguments).RequestSequence}
			}
		case ledger.TypeRuntimeCommandRequested:
			key = directoryKey{kind: directoryCommandRequest}
		case ledger.TypeRuntimeCommandReturning:
			var v ledger.RuntimeCommandReturning
			v, err = ledger.DecodeRuntimeCommandReturning(r.Payload)
			if err == nil {
				key = directoryKey{kind: directoryCommandProgress, version: v.Submission.Arguments.(ledger.CommandReturnArguments).RequestSequence}
			}
		case ledger.TypeRuntimeCommandEnded:
			var v ledger.RuntimeCommandEnded
			v, err = ledger.DecodeRuntimeCommandEnded(r.Payload)
			if err == nil {
				key = directoryKey{kind: directoryCommandProgress, version: v.Submission.Arguments.(ledger.CommandEndArguments).RequestSequence}
			}
		case ledger.TypeRuntimeFolderChangeIntended:
			key = directoryKey{kind: directoryFolderIntent}
		case ledger.TypeRuntimeFolderChangeResult:
			result, decodeErr := ledger.DecodeRuntimeFolderChangeResult(r.Payload)
			if decodeErr != nil {
				d.known = false
				return
			}
			intent := uint64(result.Submission.Arguments.(ledger.FolderResultArguments).IntentSequence)
			k := directoryKey{kind: directoryFolderIntent}
			bucket := d.rows[k]
			i, found := slices.BinarySearchFunc(bucket.rows, intent, func(r directoryRow, seq uint64) int {
				return cmp.Compare(r.sequence, seq)
			})
			if !found || bucket.count != len(bucket.rows) || !d.validRow(k, bucket.rows[i]) {
				d.known = false
				return
			}
			key = directoryKey{kind: directoryFolderResult, id: bucket.rows[i].link}
			row.linkSequence = intent
		case ledger.TypeRuntimeToolStarted:
			var v ledger.RuntimeToolStarted
			v, err = ledger.DecodeRuntimeToolStarted(r.Payload)
			key = directoryKey{kind: directoryToolStart, id: v.ToolID}
			row.link, row.linkSequence = v.EffectCommandID, r.Seq
		case ledger.TypeRuntimeToolResult:
			var v ledger.RuntimeToolResult
			v, err = ledger.DecodeRuntimeToolResult(r.Payload)
			key = directoryKey{kind: directoryToolResult, id: v.ToolID}
			d.add(directoryKey{kind: directoryContinuation, id: r.TurnID}, row)
			if err == nil && d.files[uint64(v.EffectReceiptSequence)].key.kind == directoryCommandProgress {
				row.link = r.TurnID
				d.rememberFile(key, &row, r)
			}
			if err == nil && v.EffectReceiptSequence == 0 {
				startKey := directoryKey{kind: directoryToolStart, id: v.ToolID}
				starts := d.rows[startKey]
				if len(starts.rows) != 1 || starts.count != 1 {
					d.known = false
					return
				}
				start := starts.rows[0]
				if start.sequence != uint64(v.StartedSequence) || start.checksum != start.sum(startKey) {
					d.known = false
					return
				}
				if start.link != (uuid.UUID{}) {
					d.add(directoryKey{kind: directoryRefusedEffect, id: start.link}, row)
				}
			}
		case ledger.TypeRuntimePaidReserved:
			var v ledger.RuntimePaidReserved
			v, err = ledger.DecodeRuntimePaidReserved(r.Payload)
			key = directoryKey{kind: directoryPaid, id: v.AttemptID}
			row.link, row.linkSequence = v.RouteID, uint64(v.RouteVersion)
		case ledger.TypeRuntimePaidDispatchIntent:
			var v ledger.RuntimePaidDispatchIntent
			v, err = ledger.DecodeRuntimePaidDispatchIntent(r.Payload)
			key = directoryKey{kind: directoryPaid, id: v.AttemptID}
			d.add(directoryKey{kind: directoryContinuation, id: r.TurnID}, row)
		case ledger.TypeRuntimePaidResult:
			var v ledger.RuntimePaidResult
			v, err = ledger.DecodeRuntimePaidResult(r.Payload)
			key = directoryKey{kind: directoryPaid, id: v.AttemptID}
		case ledger.TypeRuntimePaidOverrunAcknowledged:
			var v ledger.RuntimePaidOverrunAcknowledged
			v, err = ledger.DecodeRuntimePaidOverrunAcknowledged(r.Payload)
			key = directoryKey{kind: directoryPaid, id: v.AttemptID}
		case ledger.TypeRuntimePaidRouteConfigured:
			var v ledger.RuntimePaidRouteConfigured
			v, err = ledger.DecodeRuntimePaidRouteConfigured(r.Payload)
			key = directoryKey{kind: directoryRoute, id: v.RouteID, version: v.Version}
		}
		if err != nil {
			d.known = false
			return
		}
		switch key.kind {
		case directoryFolderIntent, directoryFolderResult, directoryCommandRequest, directoryCommandProgress, directoryOnlineChange, directoryOnlineRequest, directoryOnlineEnd:
			row.link = r.OperationID
			d.rememberFile(key, &row, r)
		}
		if key.kind != 0 {
			d.add(key, row)
		}
		// The manifest also checks envelope origin on otherwise unselected
		// records. Preserve that check, including unconsumed families.
		if r.TurnID != (uuid.UUID{}) {
			d.add(directoryKey{kind: directoryTurn, id: r.TurnID}, row)
		}
	}
	b := directoryBoundary{first: c.First, last: c.Last}
	b.checksum = b.sum()
	d.boundaries = append(d.boundaries, b)
	d.boundaryCount++
	d.chargedBytes += 24
	d.through, d.generation = c.Last, generation
	d.checksum = d.sum()
}

// occurrences returns copied immutable positions. Zero rows prove absence only
// at exact coverage and generation; all other misses take the legacy scan.
func (h *historyIndex) occurrences(key directoryKey, after, through uint64) ([]directoryRow, bool, error) {
	if h == nil {
		return nil, false, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	d := &h.directory
	if h.disabled || h.checksum != historyCoverageSum(h.through) || !d.valid(h.generation) || d.through != h.through {
		return nil, false, nil
	}
	if through > d.through {
		return nil, false, nil
	}
	a, aOK := d.boundary(after)
	b, bOK := d.boundary(through)
	if !aOK || !bOK {
		d.known = false
		h.generation++
		return nil, false, nil
	}
	if after > through || !a || !b {
		return nil, true, ledger.ErrCursor
	}
	bucket := d.rows[key]
	if bucket.count != len(bucket.rows) {
		d.known = false
		h.generation++
		return nil, false, nil
	}
	var rows []directoryRow
	var previous uint64
	for _, row := range bucket.rows {
		if row.sequence <= previous || !d.validRow(key, row) {
			d.known = false
			h.generation++
			return nil, false, nil
		}
		previous = row.sequence
		if row.first > after && row.last <= through {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 && through != d.through {
		return nil, false, nil
	}
	return rows, true, nil
}

// Membership at the accepted frontier does not search boundaries or decode a
// prefix. The first occurrence suffices even when foreign history repeats IDs.
func (h *historyIndex) membership(key directoryKey, through uint64) (directoryRow, bool, bool) {
	if h == nil {
		return directoryRow{}, false, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	d := &h.directory
	if h.disabled || h.checksum != historyCoverageSum(h.through) || through != h.through ||
		d.through != through || !d.valid(h.generation) {
		return directoryRow{}, false, false
	}
	bucket := d.rows[key]
	if bucket.count != len(bucket.rows) {
		d.known = false
		h.generation++
		return directoryRow{}, false, false
	}
	if len(bucket.rows) == 0 {
		return directoryRow{}, false, true
	}
	row := bucket.rows[0]
	if !d.validRow(key, row) {
		d.known = false
		h.generation++
		return directoryRow{}, false, false
	}
	return row, true, true
}

// A replay-accepted task creation is neither mid-turn nor validation output.
// Require its operation to select just that commit: a later foreign command
// can reuse the ID, in which case findCommand must still see the duplicate.
func (h *historyIndex) taskDescription(ref ledger.ArtifactRef, through uint64) bool {
	if ref.SourceSequence <= 0 || ref.Bytes < 0 {
		return false
	}
	row, found, known := h.membership(directoryKey{kind: directoryTaskDescription, version: ref.SourceSequence}, through)
	if !known || !found || row.sequence != uint64(ref.SourceSequence) || row.digest != ref.SHA256 || row.linkSequence != uint64(ref.Bytes) || !validID(row.link) {
		return false
	}
	commands, hit, err := h.occurrences(directoryKey{kind: directoryCommand, id: row.link}, 0, through)
	return hit && err == nil && len(commands) == 1 && commands[0].first == row.first && commands[0].last == row.last
}

func (d *commandDirectory) validRow(key directoryKey, row directoryRow) bool {
	if row.boundary >= uint64(len(d.boundaries)) || row.first == 0 ||
		row.first > row.sequence || row.sequence > row.last ||
		row.last > d.through || row.checksum != row.sum(key) {
		return false
	}
	b := d.boundaries[row.boundary]
	return b.first == row.first && b.last == row.last && b.checksum == b.sum()
}
