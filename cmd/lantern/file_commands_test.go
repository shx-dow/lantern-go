package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestParseLsTarget(t *testing.T) {
	cases := []struct {
		arg    string
		device string
		dir    string
		remote bool
	}{
		{arg: "desktop", remote: false},
		{arg: "desktop:", device: "desktop", dir: "", remote: true},
		{arg: "desktop:projects", device: "desktop", dir: "projects", remote: true},
		{arg: "desktop:projects:sub", device: "desktop", dir: "projects:sub", remote: true},
		{arg: "C:", remote: false},
		{arg: "C:foo", remote: false},
		{arg: "C:/foo", remote: false},
		{arg: `C:\foo`, remote: false},
		{arg: "z:bar", remote: false},
		{arg: "dir/file:name", remote: false},
		{arg: "./notes:1", remote: false},
		{arg: `dir\file:name`, remote: false},
		{arg: ":foo", remote: false},
	}
	for _, tc := range cases {
		device, dir, remote := parseLsTarget(tc.arg)
		if device != tc.device || dir != tc.dir || remote != tc.remote {
			t.Errorf("parseLsTarget(%q) = %q, %q, %v; want %q, %q, %v",
				tc.arg, device, dir, remote, tc.device, tc.dir, tc.remote)
		}
	}
}

func TestLsRoutesLocalAndRemoteListings(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantURI string
	}{
		{name: "local roots", args: []string{"ls"}, wantURI: "GET /v1/files"},
		{name: "local dir", args: []string{"ls", "archive"}, wantURI: "GET /v1/files?dir=archive"},
		{name: "remote roots", args: []string{"ls", "desktop:"}, wantURI: "GET /v1/peers/desktop/files"},
		{name: "remote dir", args: []string{"ls", "desktop:projects"}, wantURI: "GET /v1/peers/desktop/files?dir=projects"},
		{name: "remote first colon", args: []string{"ls", "desktop:projects:sub"}, wantURI: "GET /v1/peers/desktop/files?dir=projects%3Asub"},
		{name: "windows drive root", args: []string{"ls", "C:"}, wantURI: "GET /v1/files?dir=C%3A"},
		{name: "windows drive relative", args: []string{"ls", "C:foo"}, wantURI: "GET /v1/files?dir=C%3Afoo"},
		{name: "windows drive slash", args: []string{"ls", "C:/foo"}, wantURI: "GET /v1/files?dir=C%3A%2Ffoo"},
		{name: "windows drive backslash", args: []string{"ls", `C:\foo`}, wantURI: "GET /v1/files?dir=C%3A%5Cfoo"},
		{name: "separator before colon", args: []string{"ls", "dir/notes:1"}, wantURI: "GET /v1/files?dir=dir%2Fnotes%3A1"},
		{name: "dot separator before colon", args: []string{"ls", "./notes:1"}, wantURI: "GET /v1/files?dir=.%2Fnotes%3A1"},
		{name: "backslash before colon", args: []string{"ls", `dir\notes:1`}, wantURI: "GET /v1/files?dir=dir%5Cnotes%3A1"},
		{name: "explicit remote files one letter", args: []string{"remote-files", "d", "projects"}, wantURI: "GET /v1/peers/d/files?dir=projects"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFakeDaemon(t)
			stdout, stderr, code := drive(t, d, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if !strings.Contains(stdout, "notes.md") {
				t.Errorf("output is missing the listed file:\n%s", stdout)
			}
			if got := d.calledURIs(); !reflect.DeepEqual(got, []string{tc.wantURI}) {
				t.Errorf("requests = %v, want [%s]", got, tc.wantURI)
			}
		})
	}
}

func TestLsJSONMatchesFilesAndRemoteFiles(t *testing.T) {
	for _, c := range []struct {
		args []string
	}{
		{[]string{"ls", "archive"}},
		{[]string{"ls", "desktop:archive"}},
	} {
		d := newFakeDaemon(t)
		stdout, stderr, code := drive(t, d, append([]string{"--json"}, c.args...)...)
		if code != 0 {
			t.Fatalf("%v exited %d: %s", c.args, code, stderr)
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &decoded); err != nil {
			t.Fatalf("--json %v is not one JSON object: %v\n%s", c.args, err, stdout)
		}
		if _, ok := decoded["files"]; !ok {
			t.Errorf("--json %v has no files field: %v", c.args, decoded)
		}
	}
}

func TestPutSendsLocalFirstAndMatchesPushJSON(t *testing.T) {
	srv, request := pushDaemon(t, http.StatusOK, `{
		"device":"desktop","remote_path":"projects/report.txt","bytes":5,
		"sha256":"aa","local_sha256":"aa",
		"entry":{"name":"report.txt","size":5,"is_dir":false}
	}`)
	local := writeSource(t)

	putOut, putErr, code := runCLI(t, "--daemon-url", srv.URL, "--json",
		"put", local, "desktop:projects/report.txt")
	if code != 0 {
		t.Fatalf("put exited %d: %s", code, putErr)
	}
	got := request()
	if got["to"] != "desktop" {
		t.Errorf("to = %v, want desktop", got["to"])
	}
	if got["path"] != local {
		t.Errorf("path = %v, want %q", got["path"], local)
	}
	if got["remote_path"] != "projects/report.txt" {
		t.Errorf("remote_path = %v, want projects/report.txt", got["remote_path"])
	}
	if _, sent := got["overwrite"]; sent {
		t.Errorf("overwrite was sent when it was not asked for: %v", got)
	}

	pushOut, pushErr, code := runCLI(t, "--daemon-url", srv.URL, "--json",
		"push", "desktop:projects/report.txt", local)
	if code != 0 {
		t.Fatalf("push exited %d: %s", code, pushErr)
	}
	if putOut != pushOut {
		t.Errorf("put JSON differs from push JSON:\nput:  %s\npush: %s", putOut, pushOut)
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(putOut)), &decoded); err != nil {
		t.Fatalf("--json put is not one JSON object: %v\n%s", err, putOut)
	}
	if decoded["type"] != "push" || decoded["device"] != "desktop" {
		t.Errorf("unexpected JSON: %v", decoded)
	}
	if decoded["sha256"] != "aa" || decoded["local_sha256"] != "aa" || decoded["bytes"] != float64(5) {
		t.Errorf("put JSON lost push fields: %v", decoded)
	}
}

func TestPutOverwriteReachesTheDaemon(t *testing.T) {
	srv, request := pushDaemon(t, http.StatusOK, `{
		"device":"desktop","remote_path":"report.txt","bytes":5,
		"sha256":"aa","local_sha256":"aa",
		"entry":{"name":"report.txt","size":5,"is_dir":false}
	}`)
	local := writeSource(t)

	_, stderr, code := runCLI(t, "--daemon-url", srv.URL,
		"put", local, "desktop:report.txt", "--overwrite")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := request()
	if got["overwrite"] != true {
		t.Errorf("overwrite did not reach the daemon: %v", got)
	}
}

func TestPutShowsTheDaemonsRefusal(t *testing.T) {
	srv, _ := pushDaemon(t, http.StatusBadGateway, `{"error":"device is not paired for writes"}`)
	local := writeSource(t)

	_, stderr, code := runCLI(t, "--daemon-url", srv.URL,
		"put", local, "desktop:report.txt")
	if code == 0 {
		t.Fatal("a refused put exited zero")
	}
	if !strings.Contains(stderr, "device is not paired for writes") {
		t.Fatalf("the refusal reason is missing:\n%s", stderr)
	}
}

func TestPutUsageErrorsShowPutUsage(t *testing.T) {
	for _, args := range [][]string{
		{"put"},
		{"put", "report.txt"},
		{"put", "report.txt", "desktop:report.txt", "extra"},
	} {
		_, stderr, code := runCLI(t, args...)
		if code == 0 {
			t.Fatalf("%v accepted invalid usage", args)
		}
		want := "error: " + putUsage
		if got := strings.TrimSpace(stderr); got != want {
			t.Errorf("%v stderr = %q, want %q", args, got, want)
		}
	}
	for _, bad := range []string{"not-a-device", "desktop:"} {
		_, stderr, code := runCLI(t, "put", "report.txt", bad)
		if code == 0 {
			t.Fatalf("put with %q was accepted", bad)
		}
		if !strings.Contains(stderr, putUsage) {
			t.Errorf("put with %q did not show put usage:\n%s", bad, stderr)
		}
	}
}

func TestLsAndPutHelpWorkForBothForms(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{
			cmd: "ls",
			want: []string{
				"lantern ls [dir] [--json]",
				"lantern ls <device>:[dir] [--json]",
				"Use lantern ls to list local shares or lantern ls desktop: to list shares",
				"Local listings use lantern files. Remote listings use lantern remote-files.",
				"A single drive letter followed by a colon stays local.",
				"For a one-letter\ndevice alias, use lantern remote-files <alias> [dir].",
				"For a local path containing a colon, use lantern files <dir>.",
			},
		},
		{
			cmd: "put",
			want: []string{
				"lantern put <local> <device>:<path> [--overwrite] [--json]",
				"Copy a file or directory to a paired device. Give the full destination name.",
				"lantern put ./main.go desktop:projects/main.go",
				"Flags:",
				"--overwrite      replace an existing destination",
				"--json           machine-readable JSONL on stdout",
				"--daemon-url URL daemon to talk to (default http://127.0.0.1:43782)",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			helpOut, helpErr, helpCode := runCLI(t, "help", tc.cmd)
			flagOut, flagErr, flagCode := runCLI(t, tc.cmd, "--help")
			if helpCode != 0 || flagCode != 0 {
				t.Fatalf("help forms exited %d and %d\n%s%s\n%s%s",
					helpCode, flagCode, helpOut, helpErr, flagOut, flagErr)
			}
			helpText := helpOut + helpErr
			flagText := flagOut + flagErr
			if helpText != flagText {
				t.Errorf("lantern help %s and lantern %s --help differ:\n%s\n---\n%s",
					tc.cmd, tc.cmd, helpText, flagText)
			}
			for _, want := range tc.want {
				if !strings.Contains(helpText, want) {
					t.Errorf("help %s is missing %q:\n%s", tc.cmd, want, helpText)
				}
			}
		})
	}
}

func TestFilesHelpPointsAtLsForLocalListing(t *testing.T) {
	for _, args := range [][]string{
		{"help", "files"},
		{"files", "--help"},
	} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\n%s%s", args, code, stdout, stderr)
		}
		out := stdout + stderr
		for _, want := range []string{
			"Use lantern ls [dir] for the same local listing.",
			"Use lantern files <dir> for local paths containing a colon.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("lantern %v is missing %q:\n%s", args, want, out)
			}
		}
		if strings.Contains(out, `"lantern ls" is the same command.`) {
			t.Errorf("lantern %v kept the old ls alias sentence:\n%s", args, out)
		}
	}
}

func TestRemoteFilesHelpExplainsOneLetterAlias(t *testing.T) {
	want := "For a one-letter alias, use lantern remote-files <alias> [dir] because\nlantern ls treats a drive letter followed by a colon as local."
	for _, args := range [][]string{
		{"help", "remote-files"},
		{"remote-files", "--help"},
	} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\n%s%s", args, code, stdout, stderr)
		}
		out := stdout + stderr
		if !strings.Contains(out, want) {
			t.Errorf("lantern %v is missing %q:\n%s", args, want, out)
		}
	}
}

func TestHelpAllKeepsPushAndDocumentsLsPut(t *testing.T) {
	stdout, stderr, code := runCLI(t, "help", "all")
	if code != 0 {
		t.Fatalf("lantern help all exited %d\n%s%s", code, stdout, stderr)
	}
	out := stdout + stderr
	for _, want := range []string{
		"ls [dir|device:[dir]]        list local or paired device shares",
		"files [dir]                  list shared roots, or a directory under one",
		"remote-files <device> [dir]  list a peer's shared roots or a directory",
		"put <local> <device>:<path>  copy a file or directory to a paired device",
		"push <device>:<path> <local> copy a local file or directory to a paired device",
		"--overwrite       replace an existing destination on push or put",
		"lantern ls desktop:",
		"lantern ls desktop:projects",
		"lantern put ./main.go desktop:projects/main.go",
		"lantern push nas:backup/report.txt ./report.txt",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help all is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `same as "files [dir]"`) {
		t.Errorf("help all still lists ls as a files alias:\n%s", out)
	}
}
