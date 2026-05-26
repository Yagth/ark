package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	pathpkg "path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"golang.org/x/term"
)

const (
	dockerLabelManaged = "ark.managed"
	dockerLabelProject = "ark.project"
	dockerLabelID      = "ark.project_id"
)

type DockerRuntime struct {
	client *client.Client
}

func NewDockerRuntime() (*DockerRuntime, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("create Docker client: %w", err)
	}
	return &DockerRuntime{client: cli}, nil
}

func (r *DockerRuntime) Name() string {
	return RuntimeDocker
}

func (r *DockerRuntime) Available(ctx context.Context) error {
	if _, err := r.client.Ping(ctx); err != nil {
		return fmt.Errorf("Docker daemon is not available: %w", err)
	}
	return nil
}

func (r *DockerRuntime) ImageExists(ctx context.Context, tag string) (bool, error) {
	if _, _, err := r.client.ImageInspectWithRaw(ctx, tag); err != nil {
		if errdefs.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("inspect image %s: %w", tag, err)
	}
	return true, nil
}

func (r *DockerRuntime) BuildImage(ctx context.Context, spec BuildImageSpec) error {
	buildContext, err := tarDirectory(spec.ContextDir)
	if err != nil {
		return err
	}
	defer buildContext.Close()
	dockerfile := spec.Dockerfile
	if dockerfile == "" {
		dockerfile = "Containerfile"
	}
	buildArgs := map[string]*string{}
	for key, value := range spec.BuildArgs {
		v := value
		buildArgs[key] = &v
	}

	resp, err := r.client.ImageBuild(ctx, buildContext, types.ImageBuildOptions{
		Tags:       []string{spec.Tag},
		Dockerfile: dockerfile,
		BuildArgs:  buildArgs,
		Remove:     true,
	})
	if err != nil {
		return fmt.Errorf("build image %s: %w", spec.Tag, err)
	}
	defer resp.Body.Close()

	if err := streamDockerBuild(resp.Body, writerOrDefault(spec.Out, os.Stdout)); err != nil {
		return fmt.Errorf("build image %s: %w", spec.Tag, err)
	}
	return nil
}

func (r *DockerRuntime) Create(ctx context.Context, spec CreateSpec) (string, error) {
	mounts := make([]mount.Mount, 0, len(spec.Mounts))
	for _, m := range spec.Mounts {
		switch m.Type {
		case MountTypeBind:
			mounts = append(mounts, mount.Mount{
				Type:     mount.TypeBind,
				Source:   m.Source,
				Target:   m.Target,
				ReadOnly: m.ReadOnly,
			})
		case MountTypeVolume:
			mounts = append(mounts, mount.Mount{
				Type:     mount.TypeVolume,
				Source:   m.Source,
				Target:   m.Target,
				ReadOnly: m.ReadOnly,
			})
		default:
			return "", fmt.Errorf("unknown mount type %q", m.Type)
		}
	}

	networkMode := container.NetworkMode("bridge")
	if !spec.Network {
		networkMode = container.NetworkMode("none")
	}

	config := &container.Config{
		Image:      spec.Image,
		Env:        append(spec.Env, fmt.Sprintf("ARK_DOCKER_ENABLED=%t", spec.DockerEnabled)),
		WorkingDir: spec.Workdir,
		Labels: map[string]string{
			dockerLabelManaged: "true",
			dockerLabelProject: spec.ProjectName,
			dockerLabelID:      spec.ProjectID,
		},
	}
	hostConfig := &container.HostConfig{
		Mounts:      mounts,
		NetworkMode: networkMode,
		Privileged:  spec.Privileged,
		// Linux Engine doesn't map host.docker.internal by default; this makes
		// it resolve to the host so the Git broker's TCP fallback works there.
		// No-op on Docker Desktop where the mapping already exists.
		ExtraHosts: []string{"host.docker.internal:host-gateway"},
	}

	if len(spec.Ports) > 0 {
		exposed := nat.PortSet{}
		bindings := nat.PortMap{}
		for _, p := range spec.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "tcp"
			}
			port, err := nat.NewPort(proto, p.ContainerPort)
			if err != nil {
				return "", fmt.Errorf("port %s/%s: %w", p.ContainerPort, proto, err)
			}
			exposed[port] = struct{}{}
			hostIP := p.HostIP
			if hostIP == "" {
				hostIP = "127.0.0.1"
			}
			bindings[port] = append(bindings[port], nat.PortBinding{
				HostIP:   hostIP,
				HostPort: p.HostPort,
			})
		}
		config.ExposedPorts = exposed
		hostConfig.PortBindings = bindings
	}

	resp, err := r.client.ContainerCreate(ctx, config, hostConfig, &network.NetworkingConfig{}, nil, spec.Name)
	if err != nil {
		// Older Docker API versions reject the "host-gateway" magic string.
		// Retry once without it and warn — the container still works; only
		// the TCP fallback for the Git broker is at risk.
		if strings.Contains(err.Error(), "host-gateway") {
			fmt.Fprintln(os.Stderr, "ark: Docker API does not support host-gateway; Git broker TCP fallback may not reach the host")
			hostConfig.ExtraHosts = nil
			resp, err = r.client.ContainerCreate(ctx, config, hostConfig, &network.NetworkingConfig{}, nil, spec.Name)
		}
		if err != nil {
			return "", fmt.Errorf("create container %s: %w", spec.Name, err)
		}
	}
	return resp.ID, nil
}

func (r *DockerRuntime) Start(ctx context.Context, containerName string) error {
	inspect, err := r.client.ContainerInspect(ctx, containerName)
	if err == nil && inspect.State != nil && inspect.State.Running {
		return nil
	}
	if err := r.client.ContainerStart(ctx, containerName, types.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start container %s: %w", containerName, err)
	}
	return nil
}

func (r *DockerRuntime) Stop(ctx context.Context, containerName string, timeoutSeconds int) error {
	timeout := timeoutSeconds
	if err := r.client.ContainerStop(ctx, containerName, container.StopOptions{Timeout: &timeout}); err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("container %s: %w", containerName, ErrNotFound)
		}
		return fmt.Errorf("stop container %s: %w", containerName, err)
	}
	return nil
}

func (r *DockerRuntime) Remove(ctx context.Context, containerName string, force bool) error {
	if err := r.client.ContainerRemove(ctx, containerName, types.ContainerRemoveOptions{
		Force: force,
	}); err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("container %s: %w", containerName, ErrNotFound)
		}
		return fmt.Errorf("remove container %s: %w", containerName, err)
	}
	return nil
}

func (r *DockerRuntime) Exec(ctx context.Context, containerName string, spec ExecSpec) error {
	cmd := spec.Cmd
	if len(cmd) == 0 {
		cmd = []string{"/bin/zsh"}
	}
	user := spec.User
	if user == "" {
		user = "dev"
	}
	workdir := spec.Workdir
	if workdir == "" {
		workdir = "/work"
	}
	execResp, err := r.client.ContainerExecCreate(ctx, containerName, types.ExecConfig{
		AttachStdin:  spec.Stdin != nil,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          cmd,
		Env:          spec.Env,
		Tty:          spec.TTY,
		User:         user,
		WorkingDir:   workdir,
	})
	if err != nil {
		return fmt.Errorf("create exec in %s: %w", containerName, err)
	}

	hijack, err := r.client.ContainerExecAttach(ctx, execResp.ID, types.ExecStartCheck{Tty: spec.TTY})
	if err != nil {
		return fmt.Errorf("attach exec in %s: %w", containerName, err)
	}
	defer hijack.Close()

	restore, err := prepareTerminal(spec)
	if err != nil {
		return err
	}
	defer restore()

	if spec.TTY {
		resizeTTY(ctx, r.client, execResp.ID, spec)
		stopResize := watchTTYResize(ctx, r.client, execResp.ID, spec)
		defer stopResize()
	}

	if spec.Stdin != nil {
		go func() {
			defer hijack.CloseWrite()
			_, _ = io.Copy(hijack.Conn, spec.Stdin)
		}()
	} else {
		_ = hijack.CloseWrite()
	}

	var copyErr error
	if spec.TTY {
		_, copyErr = io.Copy(writerOrDefault(spec.Stdout, os.Stdout), hijack.Reader)
	} else {
		_, copyErr = stdcopy.StdCopy(
			writerOrDefault(spec.Stdout, os.Stdout),
			writerOrDefault(spec.Stderr, os.Stderr),
			hijack.Reader,
		)
	}
	if copyErr != nil && !errors.Is(copyErr, io.EOF) {
		return fmt.Errorf("stream exec output: %w", copyErr)
	}

	inspect, err := r.client.ContainerExecInspect(ctx, execResp.ID)
	if err != nil {
		return fmt.Errorf("inspect exec result: %w", err)
	}
	if inspect.ExitCode != 0 {
		return &ExitError{Code: inspect.ExitCode}
	}
	return nil
}

func (r *DockerRuntime) Inspect(ctx context.Context, containerName string) (*Container, error) {
	inspect, err := r.client.ContainerInspect(ctx, containerName)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, fmt.Errorf("container %s: %w", containerName, ErrNotFound)
		}
		return nil, fmt.Errorf("inspect container %s: %w", containerName, err)
	}
	c := &Container{
		ID:      inspect.ID,
		Name:    strings.TrimPrefix(inspect.Name, "/"),
		Image:   inspect.Config.Image,
		Status:  inspect.State.Status,
		Running: inspect.State.Running,
		Runtime: RuntimeDocker,
	}
	if inspect.NetworkSettings != nil {
		for portProto, bindings := range inspect.NetworkSettings.Ports {
			proto := portProto.Proto()
			containerPort := portProto.Port()
			for _, b := range bindings {
				c.Ports = append(c.Ports, PortMapping{
					HostIP:        b.HostIP,
					HostPort:      b.HostPort,
					ContainerPort: containerPort,
					Protocol:      proto,
				})
			}
		}
	}
	return c, nil
}

func (r *DockerRuntime) List(ctx context.Context) ([]Container, error) {
	containers, err := r.client.ContainerList(ctx, types.ContainerListOptions{
		All: true,
		Filters: filters.NewArgs(
			filters.Arg("label", dockerLabelManaged+"=true"),
		),
	})
	if err != nil {
		return nil, fmt.Errorf("list Docker containers: %w", err)
	}
	out := make([]Container, 0, len(containers))
	for _, c := range containers {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, Container{
			ID:      c.ID,
			Name:    name,
			Image:   c.Image,
			Status:  c.Status,
			Running: c.State == "running",
			Runtime: RuntimeDocker,
		})
	}
	return out, nil
}

func (r *DockerRuntime) CopyTo(ctx context.Context, containerName, hostSourcePath, containerDestDir string) error {
	source, err := filepath.Abs(hostSourcePath)
	if err != nil {
		return fmt.Errorf("resolve host source %s: %w", hostSourcePath, err)
	}
	sourceInfo, err := os.Lstat(source)
	if err != nil {
		return fmt.Errorf("stat host source %s: %w", hostSourcePath, err)
	}

	targetDir, archiveName, err := r.resolveCopyToTarget(ctx, containerName, containerDestDir, sourceInfo)
	if err != nil {
		return err
	}

	content, err := tarPathAs(source, archiveName)
	if err != nil {
		return fmt.Errorf("archive host source %s: %w", hostSourcePath, err)
	}
	defer content.Close()

	if err := r.client.CopyToContainer(ctx, containerName, targetDir, content, types.CopyToContainerOptions{}); err != nil {
		return fmt.Errorf("copy %s to %s:%s: %w", hostSourcePath, containerName, containerDestDir, err)
	}
	return nil
}

func (r *DockerRuntime) CopyFrom(ctx context.Context, containerName, containerSourcePath, hostDestDir string) error {
	hostTargetKind, err := classifyHostCopyTarget(hostDestDir)
	if err != nil {
		return err
	}

	content, stat, err := r.client.CopyFromContainer(ctx, containerName, containerSourcePath)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("container path %s:%s: %w", containerName, containerSourcePath, ErrNotFound)
		}
		return fmt.Errorf("copy %s:%s to %s: %w", containerName, containerSourcePath, hostDestDir, err)
	}
	defer content.Close()

	switch hostTargetKind {
	case hostCopyTargetDirectory:
		if err := untarIntoDirectory(content, hostDestDir); err != nil {
			return fmt.Errorf("extract %s:%s into %s: %w", containerName, containerSourcePath, hostDestDir, err)
		}
	case hostCopyTargetFile:
		if stat.Mode.IsDir() {
			return fmt.Errorf("container source %s:%s is a directory; host destination %s must be an existing directory", containerName, containerSourcePath, hostDestDir)
		}
		if err := untarSingleFileToPath(content, hostDestDir); err != nil {
			return fmt.Errorf("extract %s:%s to %s: %w", containerName, containerSourcePath, hostDestDir, err)
		}
	default:
		return fmt.Errorf("unknown host copy target kind for %s", hostDestDir)
	}
	return nil
}

func (r *DockerRuntime) CreateVolume(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	if _, err := r.client.VolumeCreate(ctx, volume.CreateOptions{
		Name: name,
		Labels: map[string]string{
			dockerLabelManaged: "true",
		},
	}); err != nil {
		return fmt.Errorf("create volume %s: %w", name, err)
	}
	return nil
}

func (r *DockerRuntime) RemoveVolume(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	if err := r.client.VolumeRemove(ctx, name, true); err != nil {
		if errdefs.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("remove volume %s: %w", name, err)
	}
	return nil
}

func streamDockerBuild(r io.Reader, out io.Writer) error {
	dec := json.NewDecoder(r)
	for {
		var msg struct {
			Stream string `json:"stream"`
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := dec.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("decode build output: %w", err)
		}
		switch {
		case msg.Error != "":
			return errors.New(msg.Error)
		case msg.Stream != "":
			fmt.Fprint(out, msg.Stream)
		case msg.Status != "":
			fmt.Fprintln(out, msg.Status)
		}
	}
}

func prepareTerminal(spec ExecSpec) (func(), error) {
	in, ok := spec.Stdin.(*os.File)
	if !spec.TTY || !ok || !term.IsTerminal(int(in.Fd())) {
		return func() {}, nil
	}
	oldState, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, fmt.Errorf("put terminal in raw mode: %w", err)
	}
	return func() {
		_ = term.Restore(int(in.Fd()), oldState)
	}, nil
}

func resizeTTY(ctx context.Context, cli *client.Client, execID string, spec ExecSpec) {
	out, ok := spec.Stdout.(*os.File)
	if !ok || !term.IsTerminal(int(out.Fd())) {
		return
	}
	width, height, err := term.GetSize(int(out.Fd()))
	if err != nil {
		return
	}
	_ = cli.ContainerExecResize(ctx, execID, types.ResizeOptions{
		Height: uint(height),
		Width:  uint(width),
	})
}

func watchTTYResize(ctx context.Context, cli *client.Client, execID string, spec ExecSpec) func() {
	out, ok := spec.Stdout.(*os.File)
	if !ok || !term.IsTerminal(int(out.Fd())) {
		return func() {}
	}
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(signals, syscall.SIGWINCH)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-signals:
				resizeTTY(ctx, cli, execID, spec)
			}
		}
	}()
	return func() {
		signal.Stop(signals)
		close(done)
	}
}

func writerOrDefault(w io.Writer, fallback io.Writer) io.Writer {
	if w != nil {
		return w
	}
	return fallback
}

func existingHostDir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve host destination %s: %w", path, err)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", fmt.Errorf("stat host destination %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("host destination %s must not be a symbolic link", path)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("host destination %s is not a directory", path)
	}
	return abs, nil
}

type hostCopyTargetKind int

const (
	hostCopyTargetDirectory hostCopyTargetKind = iota
	hostCopyTargetFile
)

func classifyHostCopyTarget(path string) (hostCopyTargetKind, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return 0, fmt.Errorf("host destination %s must not be a symbolic link", path)
		}
		if info.IsDir() {
			return hostCopyTargetDirectory, nil
		}
		if err := ensureSingleFileTarget(path); err != nil {
			return 0, err
		}
		return hostCopyTargetFile, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("stat host destination %s: %w", path, err)
	}
	if err := ensureSingleFileTarget(path); err != nil {
		return 0, err
	}
	return hostCopyTargetFile, nil
}

func (r *DockerRuntime) resolveCopyToTarget(ctx context.Context, containerName, containerDestPath string, sourceInfo os.FileInfo) (string, string, error) {
	stat, err := r.client.ContainerStatPath(ctx, containerName, containerDestPath)
	if err == nil {
		if stat.Mode.IsDir() {
			return containerDestPath, sourceInfo.Name(), nil
		}
		if sourceInfo.IsDir() {
			return "", "", fmt.Errorf("host source %s is a directory; container destination %s:%s must be an existing directory", sourceInfo.Name(), containerName, containerDestPath)
		}
		parent := pathpkg.Dir(containerDestPath)
		if _, err := r.existingContainerDir(ctx, containerName, parent); err != nil {
			return "", "", err
		}
		return parent, pathpkg.Base(containerDestPath), nil
	}
	if !errdefs.IsNotFound(err) {
		return "", "", fmt.Errorf("stat container path %s:%s: %w", containerName, containerDestPath, err)
	}
	if sourceInfo.IsDir() {
		return "", "", fmt.Errorf("host source %s is a directory; container destination %s:%s must be an existing directory", sourceInfo.Name(), containerName, containerDestPath)
	}
	parent := pathpkg.Dir(containerDestPath)
	if _, err := r.existingContainerDir(ctx, containerName, parent); err != nil {
		return "", "", err
	}
	return parent, pathpkg.Base(containerDestPath), nil
}

func (r *DockerRuntime) existingContainerDir(ctx context.Context, containerName, path string) (types.ContainerPathStat, error) {
	stat, err := r.client.ContainerStatPath(ctx, containerName, path)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return types.ContainerPathStat{}, fmt.Errorf("container path %s:%s: %w", containerName, path, ErrNotFound)
		}
		return types.ContainerPathStat{}, fmt.Errorf("stat container path %s:%s: %w", containerName, path, err)
	}
	if !stat.Mode.IsDir() {
		return types.ContainerPathStat{}, fmt.Errorf("container destination %s:%s is not a directory", containerName, path)
	}
	return stat, nil
}
