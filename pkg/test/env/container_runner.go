package env

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/log"
	"github.com/ory/dockertest/v3/docker"
)

const (
	networkBridge    = "bridge"
	osLinux          = "linux"
	RunnerTypeLocal  = "local"
	RunnerTypeRemote = "remote"
)

var containerRunnerFactories = map[string]func(cfg.Config, log.Logger, *ContainerManagerSettings) (ContainerRunner, error){
	RunnerTypeLocal:  NewContainerRunnerLocal,
	RunnerTypeRemote: NewContainerRunnerRemote,
}

type ContainerRunner interface {
	RunContainer(ctx context.Context, request ContainerRequest) (*Container, error)
	Stop(ctx context.Context) error
}

type ContainerRequest struct {
	TestName             string
	ComponentType        string
	ComponentName        string
	ContainerName        string
	ContainerDescription *ComponentContainerDescription
	ExpireAfter          time.Duration
}

func (r ContainerRequest) id() string {
	return fmt.Sprintf("%s-%s", r.ComponentType, r.ComponentName)
}

type ContainerConfig struct {
	RunnerType   string
	Hostname     string
	ExternalHost string // Host address for external containers (used by external runner)
	Auth         authSettings
	Repository   string
	Tmpfs        []TmpfsSettings
	Tag          string
	Env          map[string]string
	Files        []ContainerFile
	Cmd          []string
	PortBindings PortBindings
	ExposedPorts []string
}

// ContainerFile copies a local fixture to an absolute path in a container.
type ContainerFile struct {
	Source string `cfg:"source"`
	Target string `cfg:"target"`
}

func (c ContainerConfig) String() string {
	return fmt.Sprintf("%s:%s", c.Repository, c.Tag)
}

type PortBindings map[string]PortBinding

type PortBinding struct {
	ContainerPort int    `json:"container_port"`
	HostPort      int    `json:"host_port"`
	Protocol      string `json:"protocol"`
}

func (b PortBinding) DockerPort() string {
	return fmt.Sprintf("%d/%s", b.ContainerPort, b.Protocol)
}

type Container struct {
	typ              string
	name             string
	bindings         map[string]ContainerBinding
	internalBindings map[string]ContainerBinding // For container-to-container communication
}

// Address returns the host:port of a published binding or an error if it does not exist.
func (c *Container) Address(name string) (string, error) {
	var ok bool
	var binding ContainerBinding

	if binding, ok = c.bindings[name]; !ok {
		return "", fmt.Errorf("container %q has no port binding %q", c.name, name)
	}

	return net.JoinHostPort(binding.host, binding.port), nil
}

// getInternalAddress returns the address that should be used for container-to-container
// communication. If an internal binding exists for this name, it uses that; otherwise
// it falls back to the external binding.
func (c *Container) getInternalAddress(bindingName string) string {
	if internal, ok := c.internalBindings[bindingName]; ok {
		return internal.getAddress()
	}

	if external, ok := c.bindings[bindingName]; ok {
		return external.getAddress()
	}

	return ""
}

type ContainerBinding struct {
	host string
	port string
}

func (b ContainerBinding) getAddress() string {
	return fmt.Sprintf("%s:%s", b.host, b.port)
}

type authSettings struct {
	Username      string `cfg:"username"       default:""`
	Password      string `cfg:"password"       default:""`
	Email         string `cfg:"email"          default:""`
	ServerAddress string `cfg:"server_address" default:""`
}

func (a authSettings) GetAuthConfig() docker.AuthConfiguration {
	return docker.AuthConfiguration{
		Username:      a.Username,
		Password:      a.Password,
		Email:         a.Email,
		ServerAddress: a.ServerAddress,
	}
}

// IsEmpty returns true when username and password are empty as both are the minimum needed for authentication
func (a authSettings) IsEmpty() bool {
	return a.Username == "" && a.Password == ""
}
