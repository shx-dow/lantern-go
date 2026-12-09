package p2p

import (
	"bytes"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/protocol"
)

func TestReceiptStopsAtPageBudgetAndReportsTruncation(t *testing.T) {
	// These entries fit in batches of 64. The full listing fits the entry
	// budget but needs one more page than the reader can accept.
	entries := make([]FSEntry, (maxReceiptPages+1)*64)
	name := strings.Repeat("x", 930)
	for i := range entries {
		entries[i].Name = name
	}
	var wire bytes.Buffer
	if err := writeReceipt(&wire, FSResponse{SHA256: "digest"}, entries); err != nil {
		t.Fatal(err)
	}
	receipt, err := readReceipt(&wire)
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Truncated || len(receipt.Entries) != maxReceiptPages*64 || receipt.SHA256 != "digest" || wire.Len() != 0 {
		t.Fatalf("got %d entries, truncated=%t, digest=%q, trailing bytes=%d",
			len(receipt.Entries), receipt.Truncated, receipt.SHA256, wire.Len())
	}
}

func FuzzReadReceipt(f *testing.F) {
	var wire bytes.Buffer
	for _, frame := range []FSResponse{
		{More: true, Entries: []FSEntry{{Name: "first"}}},
		{Truncated: true, Entries: []FSEntry{{Name: "last"}}},
	} {
		if err := protocol.WriteMetadata(&wire, frame); err != nil {
			f.Fatal(err)
		}
	}
	f.Add(wire.Bytes())
	f.Fuzz(func(t *testing.T, data []byte) {
		reader := bytes.NewReader(data)
		_, _ = readReceipt(reader)
	})
}
