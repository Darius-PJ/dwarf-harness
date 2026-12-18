package ledgerexport

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

func TestGoldenRoundTrip(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/v1/export.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	decoder := NewDecoder(bytes.NewReader(raw))
	var encoded bytes.Buffer
	encoder := NewEncoder(&encoded)
	var records, included, withheld uint64
	for {
		line, err := decoder.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if line.Record != nil {
			records++
		}
		if line.Body != nil {
			if line.Body.Status == "included" || line.Body.Status == "redacted" {
				included++
			} else {
				withheld++
			}
		}
		if err := encoder.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if records != 2 || included != 1 || withheld != 1 {
		t.Fatalf("counts %d/%d/%d", records, included, withheld)
	}
	if !bytes.Equal(raw, encoded.Bytes()) {
		t.Fatal("round trip changed format bytes")
	}
}

func TestDecoderRequiresExactObjectsAndWholeCommits(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/v1/export.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(raw, []byte{'\n'})
	for _, invalid := range [][]byte{
		bytes.Replace(lines[0], []byte(`"redacted":true`), []byte(`"redacted":true,"Redacted":true`), 1),
		bytes.Replace(lines[0], []byte(`"mode":"diagnostic"`), []byte(`"mode":"diagnostic","agent_id":null`), 1),
		bytes.Replace(lines[1], []byte(`"withheld":[]`), []byte(`"withheld":[{"reason":"unsupported_payload"}]`), 1),
	} {
		if _, err := parseLine(invalid); err == nil {
			t.Fatal("non-exact object accepted")
		}
	}
	header, err := parseLine(lines[0])
	if err != nil {
		t.Fatal(err)
	}
	record, err := parseLine(lines[1])
	if err != nil {
		t.Fatal(err)
	}
	encoder := NewEncoder(io.Discard)
	if err = encoder.Write(header); err != nil {
		t.Fatal(err)
	}
	if err = encoder.Write(record); err != nil {
		t.Fatal(err)
	}
	footer, err := encoder.Footer(0)
	if err != nil {
		t.Fatal(err)
	}
	if err = encoder.Write(footer); err == nil {
		t.Fatal("missing commit companion accepted")
	}
	record.Record.Sequence = 2
	encoder = NewEncoder(io.Discard)
	if err = encoder.Write(header); err != nil {
		t.Fatal(err)
	}
	if err = encoder.Write(record); err == nil {
		t.Fatal("commit prefix omitted")
	}
}

func TestDecoderRejectsIncompleteOrChangedEvidence(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/v1/export.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	last := bytes.LastIndex(raw[:len(raw)-1], []byte{'\n'}) + 1
	cases := map[string][]byte{
		"unknown_version": bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":2`), 1),
		"missing_footer":  raw[:last],
		"changed_line":    bytes.Replace(raw, []byte(`"status":"finished"`), []byte(`"status":"refused"`), 1),
		"duplicate_key":   bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1),
		"chunk_order":     bytes.Replace(raw, []byte(`"ordinal":0`), []byte(`"ordinal":1`), 1),
		"chunk_digest":    bytes.Replace(raw, []byte(`"data":"b2sK"`), []byte(`"data":"bm8K"`), 1),
		"unknown_member":  bytes.Replace(raw, []byte(`"redacted":true`), []byte(`"redacted":true,"path":"private"`), 1),
		"invalid_utf8":    bytes.Replace(raw, []byte(`"status":"finished"`), []byte{'"', 's', 't', 'a', 't', 'u', 's', '"', ':', '"', 0xff, '"'}, 1),
		"overflow":        bytes.Replace(raw, []byte(`"through_sequence":4`), []byte(`"through_sequence":18446744073709551616`), 1),
		"trailing_line":   append(append([]byte(nil), raw...), []byte("{}\n")...),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if bytes.Equal(raw, bad) {
				t.Fatal("fixture mutation missed")
			}
			decoder := NewDecoder(bytes.NewReader(bad))
			for {
				_, err := decoder.Next()
				if errors.Is(err, io.EOF) {
					t.Fatal("accepted invalid evidence")
				}
				if err != nil {
					break
				}
			}
		})
	}
}
