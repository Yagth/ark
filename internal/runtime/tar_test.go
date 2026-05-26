package runtime

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTarPathPreservesFileBasename(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "dave.txt")
	if err := os.WriteFile(source, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	archive, err := tarPath(source)
	if err != nil {
		t.Fatalf("tarPath: %v", err)
	}
	defer archive.Close()

	names := readArchiveNames(t, archive)
	if !reflect.DeepEqual(names, []string{"dave.txt"}) {
		t.Fatalf("archive names mismatch:\n got: %v\nwant: %v", names, []string{"dave.txt"})
	}
}

func TestTarPathPreservesDirectoryBasename(t *testing.T) {
	root := filepath.Join(t.TempDir(), "dist")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.js"), []byte("1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested", "chunk.js"), []byte("2\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	archive, err := tarPath(root)
	if err != nil {
		t.Fatalf("tarPath: %v", err)
	}
	defer archive.Close()

	names := readArchiveNames(t, archive)
	want := []string{"dist/", "dist/main.js", "dist/nested/", "dist/nested/chunk.js"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("archive names mismatch:\n got: %v\nwant: %v", names, want)
	}
}

func TestTarPathAsRebasesSingleFileName(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "dave.txt")
	if err := os.WriteFile(source, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	archive, err := tarPathAs(source, "report.txt")
	if err != nil {
		t.Fatalf("tarPathAs: %v", err)
	}
	defer archive.Close()

	names := readArchiveNames(t, archive)
	if !reflect.DeepEqual(names, []string{"report.txt"}) {
		t.Fatalf("archive names mismatch:\n got: %v\nwant: %v", names, []string{"report.txt"})
	}
}

func TestUntarIntoDirectoryRejectsEscapingEntry(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	payload := []byte("owned\n")
	header := &tar.Header{
		Name: "dist/../../evil.txt",
		Mode: 0o644,
		Size: int64(len(payload)),
	}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), t.TempDir())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "escapes destination") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUntarIntoDirectoryRejectsExistingFileOverwrite(t *testing.T) {
	destDir := t.TempDir()
	target := filepath.Join(destDir, "dave.txt")
	if err := os.WriteFile(target, []byte("existing\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	payload := []byte("new\n")
	if err := tw.WriteHeader(&tar.Header{Name: "dave.txt", Mode: 0o644, Size: int64(len(payload))}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), destDir)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "file exists") && !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUntarIntoDirectoryRejectsExistingPathForSymlink(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "real.txt"}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), t.TempDir())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "symbolic links are not supported") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUntarIntoDirectoryRejectsHardLink(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	payload := []byte("hello\n")
	if err := tw.WriteHeader(&tar.Header{Name: "dist/file.txt", Mode: 0o644, Size: int64(len(payload))}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "dist/file-link.txt", Typeflag: tar.TypeLink, Linkname: "dist/file.txt"}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), t.TempDir())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "hard links are not supported") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUntarIntoDirectoryRejectsSymlinkParent(t *testing.T) {
	destDir := t.TempDir()
	outside := t.TempDir()
	linkPath := filepath.Join(destDir, "subdir")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	payload := []byte("hello\n")
	if err := tw.WriteHeader(&tar.Header{Name: "subdir/file.txt", Mode: 0o644, Size: int64(len(payload))}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), destDir)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "must not be a symbolic link") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "file.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected file outside destination: %v", err)
	}
}

func TestUntarSingleFileToPathWritesRegularFile(t *testing.T) {
	destPath := filepath.Join(t.TempDir(), "report.txt")
	payload := []byte("hello\n")

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "dave.txt", Mode: 0o644, Size: int64(len(payload))}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := untarSingleFileToPath(bytes.NewReader(buf.Bytes()), destPath); err != nil {
		t.Fatalf("untarSingleFileToPath: %v", err)
	}

	got, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("payload mismatch: got %q want %q", string(got), string(payload))
	}
}

func TestUntarSingleFileToPathRejectsMultipleEntries(t *testing.T) {
	destPath := filepath.Join(t.TempDir(), "report.txt")

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range []string{"one.txt", "two.txt"} {
		payload := []byte(name)
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(payload))}); err != nil {
			t.Fatalf("WriteHeader: %v", err)
		}
		if _, err := tw.Write(payload); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarSingleFileToPath(bytes.NewReader(buf.Bytes()), destPath)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "multiple entries") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUntarSingleFileToPathRejectsDirectoryEntry(t *testing.T) {
	destPath := filepath.Join(t.TempDir(), "report.txt")

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "dist/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarSingleFileToPath(bytes.NewReader(buf.Bytes()), destPath)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "only regular files are supported") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func readArchiveNames(t *testing.T, r io.Reader) []string {
	t.Helper()
	tr := tar.NewReader(r)
	var names []string
	for {
		header, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		names = append(names, header.Name)
	}
}
