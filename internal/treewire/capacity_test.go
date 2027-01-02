package treewire

import (
	"encoding/binary"
	"fmt"
	"testing"
)

// Exercise the manifest limits without materializing 100,000 disk files.
func TestManifestCapacity(t *testing.T) {
	data := []byte{1}
	for i := 0; i <= maxEntries; i++ {
		name := fmt.Sprintf("entry-%06d", i)
		data = binary.BigEndian.AppendUint16(data, uint16(len(name)))
		data = binary.BigEndian.AppendUint64(data, 0)
		data = append(data, name...)
		if i == maxEntries-1 {
			plan, err := parse(data, int64(len(data)))
			if err != nil || len(plan.entries) != maxEntries {
				t.Fatal(err)
			}
		}
	}
	if _, err := parse(data, int64(len(data))); err == nil {
		t.Fatal("accepted oversized manifest")
	}
}
