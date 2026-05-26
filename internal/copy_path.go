package internal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type copyEndpointKind int

const (
	copyEndpointHost copyEndpointKind = iota
	copyEndpointProject
)

type copyEndpoint struct {
	kind          copyEndpointKind
	hostPath      string
	projectName   string
	containerPath string
}

func parseCopyEndpoint(raw string) (copyEndpoint, error) {
	if idx := strings.IndexByte(raw, ':'); idx > 0 {
		name := raw[:idx]
		containerPath := raw[idx+1:]
		if !strings.Contains(name, "/") && strings.HasPrefix(containerPath, "/") {
			return copyEndpoint{
				kind:          copyEndpointProject,
				projectName:   name,
				containerPath: containerPath,
			}, nil
		}
		if !strings.Contains(name, "/") && containerPath == "" {
			return copyEndpoint{}, fmt.Errorf("project path %q must be absolute inside the container", raw)
		}
	}
	return copyEndpoint{
		kind:     copyEndpointHost,
		hostPath: raw,
	}, nil
}

func (a *App) CopyPath(ctx context.Context, srcArg, dstArg string) error {
	src, err := parseCopyEndpoint(srcArg)
	if err != nil {
		return err
	}
	dst, err := parseCopyEndpoint(dstArg)
	if err != nil {
		return err
	}
	if src.kind == dst.kind {
		return fmt.Errorf("ark cp requires exactly one host path and one project path")
	}

	if src.kind == copyEndpointHost {
		return a.copyHostToProject(ctx, src, dst)
	}
	return a.copyProjectToHost(ctx, src, dst)
}

func (a *App) copyHostToProject(ctx context.Context, src, dst copyEndpoint) error {
	if err := assertHostSourceExists(src.hostPath); err != nil {
		return err
	}

	project, rt, err := a.projectRuntime(ctx, dst.projectName)
	if err != nil {
		return err
	}
	if err := a.ensureStarted(ctx, rt, project); err != nil {
		return err
	}
	if err := rt.CopyTo(ctx, project.ContainerName, src.hostPath, dst.containerPath); err != nil {
		return err
	}
	return a.touchProject(ctx, project.Name)
}

func (a *App) copyProjectToHost(ctx context.Context, src, dst copyEndpoint) error {
	if err := assertHostCopyTarget(dst.hostPath); err != nil {
		return err
	}

	project, rt, err := a.projectRuntime(ctx, src.projectName)
	if err != nil {
		return err
	}
	if err := a.ensureStarted(ctx, rt, project); err != nil {
		return err
	}
	if err := rt.CopyFrom(ctx, project.ContainerName, src.containerPath, dst.hostPath); err != nil {
		return err
	}
	return a.touchProject(ctx, project.Name)
}

func assertHostSourceExists(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("stat host source %s: %w", path, err)
	}
	return nil
}

func assertHostDestinationDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat host destination %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("host destination %s must not be a symbolic link", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("host destination %s must be an existing directory", path)
	}
	return nil
}

func assertHostCopyTarget(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("host destination %s must not be a symbolic link", path)
		}
		if info.IsDir() {
			return nil
		}
		return assertRealHostDirectory(filepath.Dir(path), "host destination parent")
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("stat host destination %s: %w", path, err)
	}
	return assertRealHostDirectory(filepath.Dir(path), "host destination parent")
}

func assertRealHostDirectory(path string, label string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat %s %s: %w", label, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s %s must not be a symbolic link", label, path)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s %s must be an existing directory", label, path)
	}
	return nil
}
