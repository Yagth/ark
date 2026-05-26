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
	destDir := t.TempDir()
	target := filepath.Join(destDir, "link")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	sentinel := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "real.txt"}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), destDir)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "refusing to overwrite existing path") {
		t.Fatalf("unexpected error: %v", err)
	}
	data, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "keep\n" {
		t.Fatalf("existing directory contents changed: %q", string(data))
	}
}

func TestUntarIntoDirectoryCreatesHardLink(t *testing.T) {
	destDir := t.TempDir()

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

	if err := untarIntoDirectory(bytes.NewReader(buf.Bytes()), destDir); err != nil {
		t.Fatalf("untarIntoDirectory: %v", err)
	}

	original := filepath.Join(destDir, "dist", "file.txt")
	linked := filepath.Join(destDir, "dist", "file-link.txt")
	if got, err := os.ReadFile(linked); err != nil {
		t.Fatalf("ReadFile: %v", err)
	} else if string(got) != string(payload) {
		t.Fatalf("linked payload mismatch: got %q want %q", string(got), string(payload))
	}
	origInfo, err := os.Stat(original)
	if err != nil {
		t.Fatalf("Stat original: %v", err)
	}
	linkInfo, err := os.Stat(linked)
	if err != nil {
		t.Fatalf("Stat linked: %v", err)
	}
	if !os.SameFile(origInfo, linkInfo) {
		t.Fatalf("expected %s and %s to be hard linked", original, linked)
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
