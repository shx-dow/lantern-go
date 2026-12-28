package bench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/download"
	"github.com/shx-dow/lantern-go/internal/storage"
	"github.com/shx-dow/lantern-go/pkg/lantern"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func stopForTransferTest(t *testing.T, node *daemonNode) {
	t.Helper()
	if err := node.proc.(*execProcess).cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-node.done:
		if node.waitErr != nil {
			t.Fatalf("unclean stop: %v", node.waitErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SIGTERM did not stop daemon")
	}
}

// TestFetchShutdown exercises the CLI's SIGTERM path while a real fetch is
// running. Run in a disposable Linux network namespace with multicast.
func TestFetchShutdown(t *testing.T) {
	binary := os.Getenv("LANTERN_LIFECYCLE_BINARY")
	if binary == "" {
		t.Skip("set LANTERN_LIFECYCLE_BINARY to run the shutdown trial")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("use an absolute binary path")
	}
	cfg := DefaultConfig()
	cfg.LanternBinary = binary
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	env, err := newScenarioEnv(ctx, cfg, "fetch_shutdown", t.TempDir(), execLauncher{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.cleanup(); err != nil {
			t.Error(err)
		}
	})
	shared := filepath.Join(env.dir, "shared")
	outDir := filepath.Join(env.dir, "downloads")
	for _, dir := range []string{shared, outDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const name = "shutdown.bin"
	size := cfg.InterruptBytes
	digest, err := makeFixture(filepath.Join(shared, name), size, cfg.Seed)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := startStaticPair(ctx, env, nodeSpec{SharedDirs: []string{shared}}, nodeSpec{}, "read", "read")
	if err != nil {
		t.Fatal(err)
	}
	share, err := pair.server.api.Share(ctx, filepath.Join(shared, name), 0)
	if err != nil {
		t.Fatal(err)
	}
	client := pair.client
	start, err := client.api.Fetch(ctx, share.ID, outDir)
	if err != nil {
		t.Fatal(err)
	}
	progress, _, err := waitForPartialTransfer(ctx, client.api, start.ID)
	if err != nil {
		t.Fatal(err)
	}
	stopForTransferTest(t, client)
	final := filepath.Join(outDir, name)
	if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected shutdown before publication, stat: %v", err)
	}
	state, ok, err := storage.LoadResume(outDir, share.ID)
	if err != nil || !ok || state.FileSize != size || state.Offset >= size {
		t.Fatalf("invalid checkpoint after shutdown: %+v, exists=%v, err=%v", state, ok, err)
	}
	t.Logf("observed progress=%d saved offset=%d", progress.Bytes, state.Offset)
	client, err = env.restartNode(ctx, client, client.spec)
	if err != nil {
		t.Fatal(err)
	}
	start, err = client.api.Fetch(ctx, share.ID, outDir)
	if err != nil {
		t.Fatal(err)
	}
	done, _, err := waitForTerminalTransfer(ctx, client.api, start.ID, "retry")
	if err != nil || done.State != "done" {
		t.Fatalf("retry failed: %+v, %v", done, err)
	}
	if err := verifyFile(final, digest, size); err != nil {
		t.Fatal(err)
	}
	if err := requireNoResiduals(outDir, "retry"); err != nil {
		t.Fatal(err)
	}

	// A path download runs in the caller. Stop its local API daemon once
	// the caller has staged a range, then retry with the replacement API.
	path := filepath.Join(shared, name)
	target := filepath.Join(outDir, "path-download.bin")
	read := func(node *daemonNode) error {
		api := lanternclient.New(node.api.base, node.profile.Token)
		_, err := download.File(ctx, api, pair.server.status.PeerID, path, target)
		return err
	}
	doneRead := make(chan error, 1)
	go func(node *daemonNode) { doneRead <- read(node) }(client)
	waitForStagedBytes(t, ctx, outDir, ".lantern-get-*", doneRead)
	stopForTransferTest(t, client)
	select {
	case err := <-doneRead:
		if err == nil {
			t.Fatal("path download completed before the interruption")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("interrupted path download published a file: %v", err)
	}
	if err := requireNoResiduals(outDir, "path interruption"); err != nil {
		t.Fatal(err)
	}
	client, err = env.restartNode(ctx, client, client.spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := read(client); err != nil {
		t.Fatal(err)
	}
	if err := verifyFile(target, digest, size); err != nil {
		t.Fatal(err)
	}
}

// The sender withholds the end of each push until the receiving daemon exits.
// Check the old destination byte-for-byte before making an explicit retry.
func TestPushShutdown(t *testing.T) {
	binary := os.Getenv("LANTERN_LIFECYCLE_BINARY")
	if binary == "" {
		t.Skip("set LANTERN_LIFECYCLE_BINARY to run the shutdown trial")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("use an absolute binary path")
	}
	for _, tree := range []bool{false, true} {
		name := "file"
		if tree {
			name = "directory"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			cfg := DefaultConfig()
			cfg.LanternBinary = binary
			env, err := newScenarioEnv(ctx, cfg, "push_shutdown", t.TempDir(), execLauncher{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := env.cleanup(); err != nil {
					t.Error(err)
				}
			})
			inbox := filepath.Join(env.dir, "inbox")
			if err := os.Mkdir(inbox, 0700); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(inbox, "target")
			final := dest
			if tree {
				if err := os.Mkdir(dest, 0700); err != nil {
					t.Fatal(err)
				}
				final = filepath.Join(dest, "fixture.bin")
			}
			if err := os.WriteFile(final, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			const size = 512 << 10
			source := filepath.Join(env.dir, "fixture")
			if err := os.Mkdir(source, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(source, "fixture.bin")
			digest, err := makeFixture(path, size, cfg.Seed)
			if err != nil {
				t.Fatal(err)
			}
			if tree {
				path = filepath.Join(env.dir, "fixture.zip")
				if err := storage.ZipDir(source, path); err != nil {
					t.Fatal(err)
				}
			}
			payload, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			spec := nodeSpec{Name: "receiver", SharedDirs: []string{inbox}, AllowWrites: true}
			receiver, err := env.startNode(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			addr, err := staticPeerMultiaddr(receiver.status)
			if err != nil {
				t.Fatal(err)
			}
			sender, err := lantern.New(lantern.Config{
				DataDir: t.TempDir(), LoopbackOnly: true, Bootstrap: []string{"none"}, StaticPeers: []string{addr},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = sender.Close()
			}()
			if err := addTrust(ctx, receiver, sender.Node().Host.ID().String(), "sender", "read-write"); err != nil {
				t.Fatal(err)
			}
			push := sender.PushStreamRemote
			if tree {
				push = sender.PushStreamDirRemote
			}
			reader := &withheldBody{prefix: bytes.NewReader(payload[:len(payload)/2]), ctx: ctx, release: make(chan struct{})}
			done := make(chan error, 1)
			id := receiver.status.PeerID
			hash := fmt.Sprintf("%x", sha256.Sum256(payload))
			go func() {
				_, err := push(ctx, id, dest, int64(len(payload)), hash, reader, true)
				done <- err
			}()
			// Wait for the receiver to have written payload bytes, so the
			// test cannot pass by interrupting a dial or a refused push.
			waitForStagedBytes(t, ctx, inbox, ".lantern-push-*", done)
			stopForTransferTest(t, receiver)
			close(reader.release)
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("interrupted push unexpectedly succeeded")
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			got, err := os.ReadFile(final)
			if err != nil || string(got) != "original" {
				t.Fatalf("interruption changed the original: %q, %v", got, err)
			}
			receiver, err = env.restartNode(ctx, receiver, spec)
			if err != nil {
				t.Fatal(err)
			}
			addr, err = staticPeerMultiaddr(receiver.status)
			if err != nil {
				t.Fatal(err)
			}
			// A restarted daemon may listen at a different port. Make the
			// new route explicit and retain the original paired sender ID.
			info, err := peer.AddrInfoFromString(addr)
			if err != nil {
				t.Fatal(err)
			}
			net := sender.Node().Host.Network()
			_ = net.ClosePeer(info.ID)
			if err := sender.Node().Host.Connect(ctx, *info); err != nil {
				t.Fatal(err)
			}
			if _, err := push(ctx, id, dest, int64(len(payload)), hash, bytes.NewReader(payload), true); err != nil {
				t.Fatal(err)
			}
			if err := verifyFile(final, digest, size); err != nil {
				t.Fatal(err)
			}
			if files, err := filepath.Glob(filepath.Join(inbox, ".lantern-push-*")); err != nil {
				t.Fatal(err)
			} else {
				t.Logf("staging files remaining after retry: %d", len(files))
			}
		})
	}
}

func waitForStagedBytes(t *testing.T, ctx context.Context, dir, pattern string, done <-chan error) {
	t.Helper()
	for {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) == 1 {
			if fi, err := os.Stat(matches[0]); err == nil && fi.Size() > 0 {
				return
			}
		}
		select {
		case err := <-done:
			t.Fatalf("transfer ended before staging bytes: %v", err)
		default:
		}
		if err := sleepCtx(ctx, 5*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
}

type withheldBody struct {
	prefix  *bytes.Reader
	ctx     context.Context
	release chan struct{}
}

func (b *withheldBody) Read(p []byte) (int, error) {
	if b.prefix.Len() == 0 {
		select {
		case <-b.release:
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		}
	}
	return b.prefix.Read(p)
}
