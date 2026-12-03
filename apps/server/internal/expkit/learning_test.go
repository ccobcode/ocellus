package expkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/docker"
)

func TestValidateDryRunAndInstallDraftLifecycle(t *testing.T) {
	bundledDir := t.TempDir()
	runtimeDir := t.TempDir()

	writeRuleInDir(t, bundledDir, "demo-probe", `version: 2
id: demo-probe
name: Builtin Demo Probe
description: Original built-in rule
severity: medium
category: injection
fingerprint: 'http.body.title="Demo"'
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)
	if err := os.WriteFile(filepath.Join(bundledDir, "demo-probe", "main.py"), []byte("print('old')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var ranBindSource string
	runner := &fakeRunner{
		images: map[string]bool{DefaultImage: true},
		runFn: func(_ context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error) {
			if len(spec.Binds) > 0 {
				ranBindSource = spec.Binds[0].Source
			}
			onChunk([]byte("dry-run ok\n"))
			return docker.RunOutcome{ExitCode: 0}, nil
		},
	}
	svc := newEngine(runtimeDir, bundledDir, "127.0.0.1", "", runner)

	// 1. Reject traversal & missing entrypoint
	if _, err := svc.ValidateDraft(context.Background(), ExpkitDraft{
		ID:          "bad-draft",
		ProfileYAML: "version: 2\nid: bad-draft\nname: Bad\ndescription: Bad\nentrypoint: [\"python3\", \"/rule/main.py\"]\ntarget:\n  type: url\n  description: URL\n",
		Files:       []DraftFile{{Path: "../escape.py", Content: "print(1)\n"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("path traversal err = %v, want ErrInvalid", err)
	}
	if _, err := svc.ValidateDraft(context.Background(), ExpkitDraft{
		ID:          "missing-ep",
		ProfileYAML: "version: 2\nid: missing-ep\nname: Missing EP\ndescription: Missing\nentrypoint: [\"python3\", \"/rule/main.py\"]\ntarget:\n  type: url\n  description: URL\n",
		Files:       []DraftFile{{Path: "helper.py", Content: "x = 1\n"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing entrypoint err = %v, want ErrInvalid", err)
	}

	// 2. Valid draft overriding built-in rule surfaces override_builtin warning + existing source
	draft := ExpkitDraft{
		ID: "demo-probe",
		ProfileYAML: `version: 2
id: demo-probe
name: Upgraded Demo Probe
description: Improved detection rule
severity: high
category: injection
fingerprint: 'http.body.title="Demo"'
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`,
		Files: []DraftFile{
			{Path: "main.py", Content: "import json, sys\nprint('new')\n"},
		},
	}
	val, err := svc.ValidateDraft(context.Background(), draft)
	if err != nil {
		t.Fatalf("ValidateDraft: %v", err)
	}
	if !val.Valid || val.Existing == nil || !val.Existing.Builtin || val.ContentSHA256 == "" {
		t.Fatalf("unexpected validation: %+v", val)
	}
	hasOverrideWarn := false
	for _, w := range val.Warnings {
		if w.Code == "override_builtin" {
			hasOverrideWarn = true
		}
	}
	if !hasOverrideWarn {
		t.Fatalf("expected override_builtin warning, got %+v", val.Warnings)
	}

	// 3. DryRunDraft stages temp dir, executes via runner, and removes temp dir afterwards
	res, err := svc.dryRun(context.Background(), draft, RunRequest{Target: "https://example.test"}, route{}, nil)
	if err != nil || res.Verdict != "vulnerable" || !strings.Contains(res.Output, "dry-run ok") {
		t.Fatalf("DryRunDraft = (%+v, %v)", res, err)
	}
	if !strings.HasPrefix(ranBindSource, TempDir(runtimeDir)) {
		t.Fatalf("expected dry-run bind under TempDir, got %q", ranBindSource)
	}
	if _, err := os.Stat(ranBindSource); !os.IsNotExist(err) {
		t.Fatalf("expected dry-run staging dir %q to be deleted after run", ranBindSource)
	}

	// 4. InstallDraft refuses collision unless allowOverride=true
	if _, err := svc.installDraft(context.Background(), draft, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("InstallDraft without override err = %v, want ErrConflict", err)
	}
	installed, err := svc.installDraft(context.Background(), draft, true)
	if err != nil {
		t.Fatalf("InstallDraft with override: %v", err)
	}
	if !installed.Overrode || installed.Detail.Builtin || installed.Detail.Name != "Upgraded Demo Probe" {
		t.Fatalf("unexpected install result: %+v", installed)
	}
	src, err := svc.ReadSource(context.Background(), "demo-probe")
	if err != nil || src.Builtin || len(src.Files) != 1 || !strings.Contains(src.Files[0].Content, "print('new')") {
		t.Fatalf("ReadSource after install: %+v, err=%v", src, err)
	}

	// 5. DeleteRule removes the installed rule and the built-in version it overrode is back; built-in rules stay read-only
	for _, bad := range []string{"../demo-probe", "Demo", ""} {
		if _, err := svc.deleteRule(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("DeleteRule(%q) err = %v, want ErrInvalid", bad, err)
		}
	}
	if _, err := svc.deleteRule("no-such-rule"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteRule of a missing rule err = %v, want ErrNotFound", err)
	}
	restored, err := svc.deleteRule("demo-probe")
	if err != nil || !restored {
		t.Fatalf("DeleteRule of the override = (%v, %v), want the built-in restored", restored, err)
	}
	back, err := svc.Get(context.Background(), "demo-probe")
	if err != nil || !back.Builtin || back.Name != "Builtin Demo Probe" {
		t.Fatalf("Get after deleting the override = %+v, %v; want the built-in rule", back, err)
	}
	if _, err := svc.deleteRule("demo-probe"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteRule of a built-in rule err = %v, want ErrInvalid", err)
	}
	own := ExpkitDraft{
		ID:          "own-probe",
		ProfileYAML: strings.ReplaceAll(strings.ReplaceAll(draft.ProfileYAML, "id: demo-probe", "id: own-probe"), "Upgraded Demo Probe", "Own Probe"),
		Files:       draft.Files,
	}
	if _, err := svc.installDraft(context.Background(), own, false); err != nil {
		t.Fatalf("InstallDraft own-probe: %v", err)
	}
	if restored, err := svc.deleteRule("own-probe"); err != nil || restored {
		t.Fatalf("DeleteRule of an own rule = (%v, %v), want deleted with nothing restored", restored, err)
	}
	if _, err := svc.Get(context.Background(), "own-probe"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after deleting own-probe err = %v, want ErrNotFound", err)
	}
}
