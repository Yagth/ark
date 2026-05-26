package internal

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCopyPathRejectsHostToHost(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	err := app.CopyPath(ctx, "./dist", "./home")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "exactly one host path and one project path") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathRejectsProjectToProject(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	err := app.CopyPath(ctx, "app:/work/src", "other:/work/dst")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "exactly one host path and one project path") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathTreatsRelativeProjectLikePathAsHost(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	hostDir := filepath.Join(t.TempDir(), "app:work")
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	hostFile := filepath.Join(hostDir, "src")
	if err := os.WriteFile(hostFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, hostFile, "app:/work/src/"); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	if len(rt.copyToCalls) != 1 {
		t.Fatalf("CopyTo called %d times", len(rt.copyToCalls))
	}
	if got := rt.copyToCalls[0].sourcePath; got != hostFile {
		t.Fatalf("sourcePath = %q, want %q", got, hostFile)
	}
}

func TestCopyPathRejectsEmptyProjectPath(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	err := app.CopyPath(ctx, "./dist", "app:")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathTreatsColonHostPathAsHost(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	hostFile := filepath.Join(t.TempDir(), "notes:old.txt")
	if err := os.WriteFile(hostFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, hostFile, "app:/work/src/"); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	if len(rt.copyToCalls) != 1 {
		t.Fatalf("CopyTo called %d times", len(rt.copyToCalls))
	}
	if got := rt.copyToCalls[0].sourcePath; got != hostFile {
		t.Fatalf("sourcePath = %q, want %q", got, hostFile)
	}
}

func TestCopyPathTreatsColonPathWithSlashAsHost(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	hostDir := filepath.Join(t.TempDir(), "dist:old")
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	hostFile := filepath.Join(hostDir, "main.js")
	if err := os.WriteFile(hostFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, hostFile, "app:/work/src/"); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	if len(rt.copyToCalls) != 1 {
		t.Fatalf("CopyTo called %d times", len(rt.copyToCalls))
	}
	if got := rt.copyToCalls[0].sourcePath; got != hostFile {
		t.Fatalf("sourcePath = %q, want %q", got, hostFile)
	}
}

func TestCopyPathHostToProjectFileTargetDispatchesExactPath(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	hostFile := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(hostFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, hostFile, "app:/work/report.txt"); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	if len(rt.copyToCalls) != 1 {
		t.Fatalf("CopyTo called %d times", len(rt.copyToCalls))
	}
	if got := rt.copyToCalls[0].destPath; got != "/work/report.txt" {
		t.Fatalf("destPath = %q, want %q", got, "/work/report.txt")
	}
}

func TestShouldRunProjectTreatsCpAsReservedSubcommand(t *testing.T) {
	app := &App{}
	root := app.rootCommand(context.Background())
	app.reserved = collectReservedNames(root)

	if app.shouldRunProject([]string{"cp", "./dist", "app:/work/src/"}) {
		t.Fatal("cp should be treated as a reserved subcommand")
	}
}

func TestCopyPathRejectsMissingHostSource(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	err := app.CopyPath(ctx, filepath.Join(t.TempDir(), "missing"), "app:/work/src/")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "stat host source") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathMissingLeafHostDestinationIsFileTarget(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	destPath := filepath.Join(t.TempDir(), "missing")
	if err := app.CopyPath(ctx, "app:/work/src/dave.txt", destPath); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}
	if len(rt.copyFromCalls) != 1 {
		t.Fatalf("CopyFrom called %d times", len(rt.copyFromCalls))
	}
	if got := rt.copyFromCalls[0].destPath; got != destPath {
		t.Fatalf("destPath = %q, want %q", got, destPath)
	}
}

func TestCopyPathRejectsMissingHostDestinationParent(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	destPath := filepath.Join(t.TempDir(), "missing", "report.txt")
	err := app.CopyPath(ctx, "app:/work/src/dave.txt", destPath)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "stat host destination parent") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathRejectsSymlinkHostDestinationDir(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	target := filepath.Join(t.TempDir(), "real-home")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	link := filepath.Join(t.TempDir(), "home-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	err := app.CopyPath(ctx, "app:/work/src/dave.txt", link)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "must not be a symbolic link") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathRejectsSymlinkHostDestinationParent(t *testing.T) {
	ctx := context.Background()
	rt := &fakePortRuntime{}
	app, _, _ := newPortTestApp(t, "", testProject(t, nil, false), rt)

	root := t.TempDir()
	target := filepath.Join(root, "real-home")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	link := filepath.Join(root, "home-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	err := app.CopyPath(ctx, "app:/work/src/dave.txt", filepath.Join(link, "report.txt"))
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "host destination parent") || !strings.Contains(err.Error(), "must not be a symbolic link") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime should not be touched, got %v", rt.calls)
	}
}

func TestCopyPathHostToProjectStartsContainerAndDispatchesCopy(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: false, Status: "exited"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	sourceDir := filepath.Join(t.TempDir(), "dist")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "main.js"), []byte("console.log('ark')\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, sourceDir, "app:/work/mindplex/src/"); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	wantCalls := []string{"Inspect", "Start", "CopyTo"}
	if !reflect.DeepEqual(rt.calls, wantCalls) {
		t.Fatalf("calls mismatch:\n got: %v\nwant: %v", rt.calls, wantCalls)
	}
	if len(rt.copyToCalls) != 1 {
		t.Fatalf("CopyTo called %d times", len(rt.copyToCalls))
	}
	got := rt.copyToCalls[0]
	if got.containerName != project.ContainerName || got.sourcePath != sourceDir || got.destPath != "/work/mindplex/src/" {
		t.Fatalf("unexpected CopyTo call: %#v", got)
	}
	updated := mustRegistryProject(t, app, project.Name)
	if !updated.LastUsedAt.After(project.LastUsedAt) {
		t.Fatalf("LastUsedAt not updated: got %s want after %s", updated.LastUsedAt, project.LastUsedAt)
	}
}

func TestCopyPathUsesRunningContainerWithoutStart(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	sourceFile := filepath.Join(t.TempDir(), "dave.txt")
	if err := os.WriteFile(sourceFile, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, sourceFile, "app:/work/mindplex/src/"); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	wantCalls := []string{"Inspect", "CopyTo"}
	if !reflect.DeepEqual(rt.calls, wantCalls) {
		t.Fatalf("calls mismatch:\n got: %v\nwant: %v", rt.calls, wantCalls)
	}
}

func TestCopyPathProjectToHostStartsContainerAndDispatchesCopy(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: false, Status: "exited"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	destDir := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if err := app.CopyPath(ctx, "app:/work/mindplex/src/dave.txt", destDir); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	wantCalls := []string{"Inspect", "Start", "CopyFrom"}
	if !reflect.DeepEqual(rt.calls, wantCalls) {
		t.Fatalf("calls mismatch:\n got: %v\nwant: %v", rt.calls, wantCalls)
	}
	if len(rt.copyFromCalls) != 1 {
		t.Fatalf("CopyFrom called %d times", len(rt.copyFromCalls))
	}
	got := rt.copyFromCalls[0]
	if got.containerName != project.ContainerName || got.sourcePath != "/work/mindplex/src/dave.txt" || got.destPath != destDir {
		t.Fatalf("unexpected CopyFrom call: %#v", got)
	}
	updated := mustRegistryProject(t, app, project.Name)
	if !updated.LastUsedAt.After(project.LastUsedAt) {
		t.Fatalf("LastUsedAt not updated: got %s want after %s", updated.LastUsedAt, project.LastUsedAt)
	}
}

func TestCopyPathProjectToHostFileTargetDispatchesExactPath(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	destPath := filepath.Join(t.TempDir(), "report.txt")
	if err := app.CopyPath(ctx, "app:/work/src/dave.txt", destPath); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	if len(rt.copyFromCalls) != 1 {
		t.Fatalf("CopyFrom called %d times", len(rt.copyFromCalls))
	}
	if got := rt.copyFromCalls[0].destPath; got != destPath {
		t.Fatalf("destPath = %q, want %q", got, destPath)
	}
}

func TestCopyPathProjectToHostFileTargetStartsContainerAndDispatchesCopy(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: false, Status: "exited"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	destPath := filepath.Join(t.TempDir(), "report.txt")
	if err := app.CopyPath(ctx, "app:/work/mindplex/src/report.txt", destPath); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	wantCalls := []string{"Inspect", "Start", "CopyFrom"}
	if !reflect.DeepEqual(rt.calls, wantCalls) {
		t.Fatalf("calls mismatch:\n got: %v\nwant: %v", rt.calls, wantCalls)
	}
	if len(rt.copyFromCalls) != 1 {
		t.Fatalf("CopyFrom called %d times", len(rt.copyFromCalls))
	}
	got := rt.copyFromCalls[0]
	if got.containerName != project.ContainerName || got.sourcePath != "/work/mindplex/src/report.txt" || got.destPath != destPath {
		t.Fatalf("unexpected CopyFrom call: %#v", got)
	}
}

func TestCopyPathProjectToExistingHostFileTargetDispatchesCopy(t *testing.T) {
	ctx := context.Background()
	project := testProject(t, nil, false)
	rt := &fakePortRuntime{
		inspectResults: []*Container{{Running: true, Status: "running"}},
	}
	app, _, _ := newPortTestApp(t, "", project, rt)

	destPath := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(destPath, []byte("existing\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := app.CopyPath(ctx, "app:/work/mindplex/src/report.txt", destPath); err != nil {
		t.Fatalf("CopyPath: %v", err)
	}

	wantCalls := []string{"Inspect", "CopyFrom"}
	if !reflect.DeepEqual(rt.calls, wantCalls) {
		t.Fatalf("calls mismatch:\n got: %v\nwant: %v", rt.calls, wantCalls)
	}
	if got := rt.copyFromCalls[0].destPath; got != destPath {
		t.Fatalf("destPath = %q, want %q", got, destPath)
	}
}
