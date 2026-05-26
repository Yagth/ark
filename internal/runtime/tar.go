package runtime

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func tarDirectory(root string) (io.ReadCloser, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("stat build context %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("build context is not a directory: %s", root)
	}

	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == root {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			header, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			header.Name = filepath.ToSlash(rel)
			if err := tw.WriteHeader(header); err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			_, err = io.Copy(tw, file)
			return err
		})
		closeErr := tw.Close()
		if err == nil {
			err = closeErr
		}
		_ = pw.CloseWithError(err)
	}()
	return pr, nil
}

func tarPath(path string) (io.ReadCloser, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	return tarPathAs(path, info.Name())
}

func tarPathAs(path, archiveRoot string) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := writeTarResource(tw, path, archiveRoot)
		closeErr := tw.Close()
		if err == nil {
			err = closeErr
		}
		_ = pw.CloseWithError(err)
	}()
	return pr, nil
}

func writeTarResource(tw *tar.Writer, sourcePath, archiveRoot string) error {
	info, err := os.Lstat(sourcePath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return writeTarEntry(tw, sourcePath, archiveRoot, info)
	}
	return filepath.WalkDir(sourcePath, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(sourcePath, path)
		if err != nil {
			return err
		}
		name := archiveRoot
		if rel != "." {
			name = filepath.Join(archiveRoot, rel)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return writeTarEntry(tw, path, name, info)
	})
}

func writeTarEntry(tw *tar.Writer, sourcePath, archiveName string, info fs.FileInfo) error {
	linkTarget := ""
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(sourcePath)
		if err != nil {
			return fmt.Errorf("read symlink %s: %w", sourcePath, err)
		}
		linkTarget = target
	}
	header, err := tar.FileInfoHeader(info, linkTarget)
	if err != nil {
		return err
	}
	header.Name = filepath.ToSlash(archiveName)
	if info.IsDir() && !strings.HasSuffix(header.Name, "/") {
		header.Name += "/"
	}
	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	file, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(tw, file)
	return err
}

func untarIntoDirectory(r io.Reader, destDir string) error {
	if _, err := ensureRealDirectory(destDir, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := archiveTargetPath(destDir, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if _, err := ensureRealDirectory(target, os.FileMode(header.Mode)); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := ensureExtractedParentDir(target); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(header.Mode))
			if err != nil {
				return err
			}
			if _, err := io.Copy(file, tr); err != nil {
				_ = file.Close()
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			return fmt.Errorf("symbolic links are not supported when copying to the host: %s", header.Name)
		case tar.TypeLink:
			return fmt.Errorf("hard links are not supported when copying to the host: %s", header.Name)
		default:
			return fmt.Errorf("unsupported tar entry type %q for %s", string(header.Typeflag), header.Name)
		}
	}
}

func untarSingleFileToPath(r io.Reader, destPath string) error {
	if err := ensureSingleFileTarget(destPath); err != nil {
		return err
	}

	tr := tar.NewReader(r)
	header, err := tr.Next()
	if errors.Is(err, io.EOF) {
		return errors.New("archive did not contain a file")
	}
	if err != nil {
		return err
	}
	switch header.Typeflag {
	case tar.TypeReg, tar.TypeRegA:
	default:
		return fmt.Errorf("only regular files are supported when copying to a host file target: %s", header.Name)
	}

	file, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(header.Mode))
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(destPath)
		}
	}()
	if _, err := io.Copy(file, tr); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}

	if _, err := tr.Next(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("archive contained multiple entries")
		}
		return err
	}
	cleanup = false
	return nil
}

func archiveTargetPath(destDir, name string) (string, error) {
	cleanName := filepath.Clean(name)
	if cleanName == "." {
		return destDir, nil
	}
	target := filepath.Join(destDir, cleanName)
	rel, err := filepath.Rel(destDir, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("archive entry %s escapes destination %s", name, destDir)
	}
	return target, nil
}

func ensureExtractedParentDir(path string) error {
	_, err := ensureRealDirectory(filepath.Dir(path), 0o755)
	return err
}

func ensureRealDirectory(path string, perm os.FileMode) (string, error) {
	path = filepath.Clean(path)
	if err := ensureRealDirectoryPath(filepath.Clean(path), perm); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

func ensureRealDirectoryPath(path string, perm os.FileMode) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %s must not be a symbolic link", path)
		}
		if !info.IsDir() {
			return fmt.Errorf("path %s exists and is not a directory", path)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if parent != path {
		if err := ensureRealDirectoryPath(parent, 0o755); err != nil {
			return err
		}
	}
	return os.Mkdir(path, perm)
}

func ensureSingleFileTarget(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("path %s already exists", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := ensureRealDirectory(filepath.Dir(path), 0o755)
	return err
}
