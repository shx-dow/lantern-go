package blockwire

import (
	"bytes"
	"encoding/binary"
	"io"
	"math/rand"
	"testing"
)

func TestMixedBlocks(t *testing.T) {
	random := make([]byte, maxBlock)
	rand.New(rand.NewSource(4)).Read(random)
	repeated := bytes.Repeat([]byte("x"), maxBlock)
	if Useful(bytes.NewReader(random), maxBlock) || !Useful(bytes.NewReader(repeated), maxBlock) || Useful(bytes.NewReader(repeated), MinSize-1) {
		t.Fatal("wrong sample decision")
	}
	data := append(append(repeated, random...), 1, 2)
	var buf bytes.Buffer
	w := Writer{W: &buf}
	if n, err := w.Write(data); err != nil || n != len(data) {
		t.Fatal(n, err)
	}
	if int(w.WireBytes) != buf.Len() || buf.Len() >= len(data)*3/4 {
		t.Fatal(buf.Len())
	}
	first := binary.BigEndian.Uint32(buf.Bytes())
	if first >= maxBlock || binary.BigEndian.Uint32(buf.Bytes()[4+first:]) != raw|maxBlock {
		t.Fatal("wrong encoding")
	}
	r := Reader{R: &buf, Remaining: int64(len(data))}
	var result bytes.Buffer
	if _, err := io.CopyBuffer(&result, &r, make([]byte, 53)); err != nil || !bytes.Equal(result.Bytes(), data) || r.WireBytes != w.WireBytes || r.Remaining != 0 {
		t.Fatal(err, r.WireBytes)
	}
}

func TestInvalidBlocks(t *testing.T) {
	var buf bytes.Buffer
	w := Writer{W: &buf}
	if _, err := w.Write(make([]byte, maxBlock)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{
		{0, 0, 0, 0}, {0xff, 0xff, 0xff, 0xff}, {0x80, 0, 0, 1}, {0, 0, 0, 2, 0xff, 0xff},
		{0, 0, 0, 5, 0xff, 0xff, 0xff, 0xff, 0x0f}, buf.Bytes(), buf.Bytes()[:buf.Len()-1],
	} {
		r := Reader{R: bytes.NewReader(bad), Remaining: maxBlock - 1}
		if n, err := r.Read(make([]byte, 1024)); n != 0 || err == nil {
			t.Fatal(n, err)
		}
	}
	tree := Reader{R: &buf, Tree: true}
	if _, err := tree.Read(make([]byte, 64)); err == nil {
		t.Fatal("block exceeded tree field")
	}
}

func TestDirectFrameRead(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		data := make([]byte, maxBlock)
		if !compressed {
			rand.New(rand.NewSource(43)).Read(data)
		}
		var wire bytes.Buffer
		writer := Writer{W: &wire}
		if _, err := writer.Write(data); err != nil {
			t.Fatal(err)
		}
		r := Reader{R: &wire, Remaining: int64(len(data))}
		got := make([]byte, len(data))
		if _, err := io.ReadFull(&r, got); err != nil || !bytes.Equal(data, got) || r.Remaining != 0 || r.WireBytes != writer.WireBytes || r.decoded != nil || (!compressed && r.encoded != nil) {
			t.Fatal("failed direct read", err)
		}
	}
}
