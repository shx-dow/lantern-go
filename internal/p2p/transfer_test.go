package p2p

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/shx-dow/lantern-go/internal/crypto"
	"github.com/shx-dow/lantern-go/internal/storage"
)

func TestTransferRoundTripAcrossTwoHosts(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	name := "résumé.bin"
	sourcePath := filepath.Join(sourceDir, name)
	want := make([]byte, 3*crypto.ChunkSize+123)
	for i := range want {
		want[i] = byte(i % 251)
	}
	if err := os.WriteFile(sourcePath, want, 0600); err != nil {
		t.Fatal(err)
	}

	senderHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer senderHost.Close()
	receiverHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer receiverHost.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sender := &Node{Host: senderHost, ctx: ctx}
	receiver := &Node{Host: receiverHost, ctx: ctx}
	code := "0123456789abcdef0123456789abcdef"
	progress := make(chan TransferProgress, 32)
	sender.RegisterShareHandler(fsCtx(t), code, sourcePath, progress)

	pi := peer.AddrInfo{ID: senderHost.ID(), Addrs: senderHost.Addrs()}
	transferCtx, transferCancel := context.WithTimeout(ctx, 10*time.Second)
	defer transferCancel()
	if err := receiver.receiveFile(transferCtx, pi, code, outputDir, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(outputDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("received file differs from source")
	}
}

func TestTransferResumesAndVerifiesExistingPrefix(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	name := "resume.bin"
	sourcePath := filepath.Join(sourceDir, name)
	want := make([]byte, 2*crypto.ChunkSize+17)
	for i := range want {
		want[i] = byte((i * 7) % 251)
	}
	if err := os.WriteFile(sourcePath, want, 0600); err != nil {
		t.Fatal(err)
	}
	code := "abcdef0123456789abcdef0123456789"
	prefix := crypto.ChunkSize + 31
	partial, err := storage.PartialPath(outputDir, code, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, want[:prefix], 0600); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveResume(outputDir, storage.ResumeState{
		Code: code, FileName: name, FileSize: int64(len(want)), Offset: int64(prefix),
	}); err != nil {
		t.Fatal(err)
	}

	senderHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer senderHost.Close()
	receiverHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer receiverHost.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender := &Node{Host: senderHost, ctx: ctx}
	receiver := &Node{Host: receiverHost, ctx: ctx}
	sender.RegisterShareHandler(fsCtx(t), code, sourcePath, make(chan TransferProgress, 32))
	pi := peer.AddrInfo{ID: senderHost.ID(), Addrs: senderHost.Addrs()}
	if err := receiver.receiveFile(ctx, pi, code, outputDir, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(outputDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("resumed file differs from source")
	}
}

func TestTwoSharesOnOneHostDispatchIndependently(t *testing.T) {
	sourceDir := t.TempDir()
	outA := t.TempDir()
	outB := t.TempDir()
	pathA := filepath.Join(sourceDir, "a.bin")
	pathB := filepath.Join(sourceDir, "b.bin")
	wantA := []byte("alpha-payload-12345")
	wantB := []byte("beta-payload-67890-longer")
	if err := os.WriteFile(pathA, wantA, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, wantB, 0600); err != nil {
		t.Fatal(err)
	}

	senderHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer senderHost.Close()
	receiverHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer receiverHost.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender := &Node{Host: senderHost, ctx: ctx}
	receiver := &Node{Host: receiverHost, ctx: ctx}
	codeA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	codeB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := sender.RegisterShareHandler(fsCtx(t), codeA, pathA, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}
	if err := sender.RegisterShareHandler(fsCtx(t), codeB, pathB, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}

	pi := peer.AddrInfo{ID: senderHost.ID(), Addrs: senderHost.Addrs()}
	if err := receiver.receiveFile(ctx, pi, codeA, outA, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}
	if err := receiver.receiveFile(ctx, pi, codeB, outB, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}

	gotA, err := os.ReadFile(filepath.Join(outA, "a.bin"))
	if err != nil {
		t.Fatal(err)
	}
	gotB, err := os.ReadFile(filepath.Join(outB, "b.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotA) != string(wantA) || string(gotB) != string(wantB) {
		t.Fatal("multi-share dispatch returned wrong files")
	}
}

func TestTransferWrongCodeIsRejected(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "secret.bin")
	if err := os.WriteFile(sourcePath, []byte("top secret"), 0600); err != nil {
		t.Fatal(err)
	}

	senderHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer senderHost.Close()
	receiverHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer receiverHost.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sender := &Node{Host: senderHost, ctx: ctx}
	receiver := &Node{Host: receiverHost, ctx: ctx}
	if err := sender.RegisterShareHandler(fsCtx(t), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", sourcePath, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}

	pi := peer.AddrInfo{ID: senderHost.ID(), Addrs: senderHost.Addrs()}
	transferCtx, transferCancel := context.WithTimeout(ctx, 10*time.Second)
	defer transferCancel()
	if err := receiver.receiveFile(transferCtx, pi, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", outputDir, make(chan TransferProgress, 32)); err == nil {
		t.Fatal("transfer with wrong code succeeded")
	}
}

func TestTransferCorruptPrefixFailsHashCheck(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	name := "corrupt.bin"
	sourcePath := filepath.Join(sourceDir, name)
	want := make([]byte, 2*crypto.ChunkSize+17)
	for i := range want {
		want[i] = byte((i * 7) % 251)
	}
	if err := os.WriteFile(sourcePath, want, 0600); err != nil {
		t.Fatal(err)
	}
	code := "1234567890abcdef1234567890abcdef"
	prefix := crypto.ChunkSize + 31
	corrupt := bytes.Clone(want[:prefix])
	corrupt[prefix-1] ^= 1
	partial, err := storage.PartialPath(outputDir, code, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveResume(outputDir, storage.ResumeState{
		Code: code, FileName: name, FileSize: int64(len(want)), Offset: int64(prefix),
	}); err != nil {
		t.Fatal(err)
	}

	senderHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer senderHost.Close()
	receiverHost, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.SwarmOpts(swarm.WithDialTimeout(testDialTimeout)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer receiverHost.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender := &Node{Host: senderHost, ctx: ctx}
	receiver := &Node{Host: receiverHost, ctx: ctx}
	if err := sender.RegisterShareHandler(fsCtx(t), code, sourcePath, make(chan TransferProgress, 32)); err != nil {
		t.Fatal(err)
	}
	pi := peer.AddrInfo{ID: senderHost.ID(), Addrs: senderHost.Addrs()}
	if err := receiver.receiveFile(ctx, pi, code, outputDir, make(chan TransferProgress, 32)); err == nil {
		t.Fatal("corrupt resume prefix was accepted")
	}
}

// The partial's name is predictable, so another process able to write to the
// output directory can plant a symlink there. The download must refuse it
// rather than open through it and truncate whatever it points at.
func TestTransferRefusesASymlinkAtThePartialPath(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	name := "notes.txt"
	sourcePath := filepath.Join(sourceDir, name)
	if err := os.WriteFile(sourcePath, []byte("the real file"), 0600); err != nil {
		t.Fatal(err)
	}

	const code = "abababababababababababababababab"
	sender := fsHost(t)
	registerShare(t, sender, code, sourcePath)
	receiver := fsHost(t)

	partial, err := storage.PartialPath(outputDir, code, name)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "precious.txt")
	if err := os.WriteFile(outside, []byte("precious"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, partial); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if err := receiver.receiveFile(fsCtx(t), peerAddr(sender), code, outputDir, make(chan TransferProgress, 32)); err == nil {
		t.Fatal("a download wrote through a symlink planted at its partial path")
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("the file outside the output directory was removed: %v", err)
	}
	if string(got) != "precious" {
		t.Fatalf("the file outside the output directory was overwritten through the symlink: %q", got)
	}
	if _, err := os.Stat(filepath.Join(outputDir, name)); !os.IsNotExist(err) {
		t.Fatal("a refused download still published a file")
	}
}

// A dangling symlink is the case a create-then-verify cannot undo: opening
// through it creates the missing target outside the output directory before
// any check runs. Creating exclusively refuses the link itself, so the target
// is never created.
func TestTransferRefusesADanglingSymlinkAtThePartialPath(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	name := "notes.txt"
	sourcePath := filepath.Join(sourceDir, name)
	if err := os.WriteFile(sourcePath, []byte("the real file"), 0600); err != nil {
		t.Fatal(err)
	}

	const code = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	sender := fsHost(t)
	registerShare(t, sender, code, sourcePath)
	receiver := fsHost(t)

	partial, err := storage.PartialPath(outputDir, code, name)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "not-yet-a-file")
	if err := os.Symlink(outside, partial); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if err := receiver.receiveFile(fsCtx(t), peerAddr(sender), code, outputDir, make(chan TransferProgress, 32)); err == nil {
		t.Fatal("a download wrote through a dangling symlink planted at its partial path")
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Fatalf("a refused download created the symlink target outside the output directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, name)); !os.IsNotExist(err) {
		t.Fatal("a refused download still published a file")
	}
}

// A resumed partial passes the "same file" check even when it is a hard link,
// because both names really are one inode. Truncating it then rewrites the
// linked file outside the output directory, so a partial with a second name is
// refused instead of resumed.
func TestTransferRefusesAHardLinkAtAResumedPartialPath(t *testing.T) {
	sourceDir := t.TempDir()
	outputDir := t.TempDir()
	name := "notes.txt"
	sourcePath := filepath.Join(sourceDir, name)
	if err := os.WriteFile(sourcePath, []byte("the real file"), 0600); err != nil {
		t.Fatal(err)
	}

	const code = "efefefefefefefefefefefefefefefef"
	sender := fsHost(t)
	registerShare(t, sender, code, sourcePath)
	receiver := fsHost(t)

	partial, err := storage.PartialPath(outputDir, code, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, []byte("partial!"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveResume(outputDir, storage.ResumeState{
		Code: code, FileName: name, FileSize: int64(len("the real file")), Offset: int64(len("partial!")),
	}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "precious.txt")
	const precious = "precious data that must survive the resume"
	if err := os.WriteFile(outside, []byte(precious), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(partial); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, partial); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}

	if err := receiver.receiveFile(fsCtx(t), peerAddr(sender), code, outputDir, make(chan TransferProgress, 32)); err == nil {
		t.Fatal("a download resumed into a hard-linked partial")
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("the file outside the output directory was removed: %v", err)
	}
	if string(got) != precious {
		t.Fatalf("the file outside the output directory was rewritten through a hard link: %q", got)
	}
}

// A partial is readable and linkable by any account that can reach the output
// directory unless it is created private. The mode asked for at the end of the
// transfer is applied after the bytes land, so nothing can watch the download
// through a partial it made a second name for.
func TestOpenPartialKeepsThePartialPrivate(t *testing.T) {
	// Windows chmod only carries the read-only bit; there is no 0600 to
	// assert. The narrowing still runs, it just means something else there.
	posixOnly(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "partial")

	f, err := openPartial(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != partialMode {
		t.Fatalf("a new partial was created %04o, not %04o", perm, partialMode)
	}

	// A partial left behind by an older attempt may have been created wider, so
	// reopening it narrows it before any byte is written.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err = openPartial(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != partialMode {
		t.Fatalf("a resumed partial stayed %04o, not %04o", perm, partialMode)
	}
}
