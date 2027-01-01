package delta

import (
	"bytes"
	"encoding/binary"
	"io"
	"math/rand"
	"net"
	"os"
	"testing"
	"time"
)

func transfer(t *testing.T, c *Cache, data []byte) Stats {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetDeadline(time.Now().Add(10 * time.Second))
	b.SetDeadline(time.Now().Add(10 * time.Second))
	var got bytes.Buffer
	done := make(chan error, 1)
	go func() { _, err := c.ReceiveFile(b, &got, int64(len(data))); done <- err }()
	var stats Stats
	if _, err := stats.SendFile(a, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatal("roundtrip", err)
	}
	return stats
}
func TestResumeAndInsert(t *testing.T) {
	state := t.TempDir()
	data := make([]byte, 3*window)
	rand.New(rand.NewSource(28)).Read(data)
	c := Open(state, "alice", "a")
	if c == nil {
		t.Fatal("no cache")
	}
	// Stop after one full window and an incomplete second window.
	a, b := net.Pipe()
	a.SetDeadline(time.Now().Add(10 * time.Second))
	b.SetDeadline(time.Now().Add(10 * time.Second))
	done := make(chan error, 1)
	go func() { _, err := c.ReceiveFile(b, io.Discard, int64(len(data))); done <- err }()
	var stats Stats
	if err := stats.Send(a, [][]byte{data[:window]}); err != nil {
		t.Fatal(err)
	}
	a.Write([]byte{0})
	a.Close()
	if err := <-done; err == nil {
		t.Fatal("accepted interruption")
	}
	b.Close()
	c.Close()
	c = Open(state, "alice", "a")
	defer c.Close()
	if got := transfer(t, c, data); got.Sent != 2*window {
		t.Fatal(got)
	}
	if got := transfer(t, c, data); got.Sent != 0 {
		t.Fatal(got)
	}
	shifted := append([]byte("inserted"), data...)
	if got := transfer(t, c, shifted); got.Sent >= int64(len(data))/2 {
		t.Fatal(got)
	}
	other := Open(state, "bob", "a")
	defer other.Close()
	if got := transfer(t, other, data); got.Sent != int64(len(data)) {
		t.Fatal("cross-peer reuse", got)
	}
	if Open(state, "alice", "a") != nil {
		t.Fatal("concurrent access")
	}
}

func TestCorruptCacheAndEviction(t *testing.T) {
	state := t.TempDir()
	c := Open(state, "peer", "a")
	data := bytes.Repeat([]byte("a"), MinSize)
	transfer(t, c, data)
	id := c.id
	if _, err := c.f.WriteAt([]byte("b"), record); err != nil {
		t.Fatal(err)
	}
	if _, err := c.f.WriteAt([]byte{1}, c.end); err != nil {
		t.Fatal(err)
	}
	c.Close()
	c = Open(state, "peer", "a")
	if got := transfer(t, c, data); got.Sent != MinSize {
		t.Fatal(got)
	}
	c.Close()
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(id, old, old); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"b", "c", "d", "e"} {
		c := Open(state, "peer", key)
		if c == nil {
			t.Fatal(key)
		}
		c.Close()
	}
	if _, err := os.Stat(id); !os.IsNotExist(err) {
		t.Fatal("old entry not evicted", err)
	}
}

func TestInvalidOffer(t *testing.T) {
	c := Open(t.TempDir(), "peer", "a")
	defer c.Close()
	for _, size := range []uint32{0, 1, 2, maxChunk + 1} {
		var offer bytes.Buffer
		offer.Write([]byte{0, 1})
		offer.Write(binary.BigEndian.AppendUint32(nil, size))
		offer.Write(make([]byte, 32))
		offer.Write([]byte("xx"))
		if err := c.Receive(&offer, make([]byte, 2)); err == nil {
			t.Fatal("accepted invalid chunk", size)
		}
		if len(c.index) != 0 {
			t.Fatal("cached invalid chunk")
		}
	}
}

func TestIndexRestartAndRepair(t *testing.T) {
	state := t.TempDir()
	data := make([]byte, 2*window+91)
	rand.New(rand.NewSource(781)).Read(data)
	c := Open(state, "peer", "dest")
	if c == nil {
		t.Fatal("no cache")
	}
	id := c.id
	var dst bytes.Buffer
	if n, e := c.SeedFile(bytes.NewReader(data), &dst, int64(len(data))); e != nil || n != int64(len(data)) || !bytes.Equal(dst.Bytes(), data) {
		t.Fatal(n, e)
	}
	c.Close()
	cold := func() *Cache {
		mu.Lock()
		delete(hot, id)
		mu.Unlock()
		c := Open(state, "peer", "dest")
		if c == nil {
			t.Fatal("missing cache")
		}
		return c
	}
	c = cold()
	if c.dirty || transfer(t, c, data).Sent != 0 {
		t.Fatal("checkpoint was not reused")
	}
	c.Close()
	if err := os.WriteFile(id+".idx", []byte("torn"), 0600); err != nil {
		t.Fatal(err)
	}
	c = cold()
	if !c.dirty || transfer(t, c, data).Sent != 0 {
		t.Fatal("index was not rebuilt")
	}
	c.Close()
	if err := os.Truncate(id, 0); err != nil {
		t.Fatal(err)
	}
	c = Open(state, "peer", "dest")
	defer c.Close()
	if !c.Empty() {
		t.Fatal("accepted obsolete log")
	}
}
