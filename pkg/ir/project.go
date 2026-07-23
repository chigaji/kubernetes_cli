// Package ir defines the stable, platform-neutral application model shared by
// the parser and translator.
package ir

import "time"

// SourceRef identifies a user-controlled field in an input file.
type SourceRef struct {
	File   string
	Path   string
	Line   int
	Column int
}

// ComposeProject is the validated representation of one Compose project.
type ComposeProject struct {
	Name       string
	SourcePath string
	Services   []Service
	Volumes    []Volume
	Configs    []ConfigFile
	Secrets    []SecretFile
	Labels     map[string]string
}

// WorkloadKind records an explicit or inferred workload classification.
type WorkloadKind string

const (
	WorkloadAuto      WorkloadKind = "auto"
	WorkloadStateless WorkloadKind = "stateless"
	WorkloadStateful  WorkloadKind = "stateful"
)

// Service is a normalized application workload.
type Service struct {
	Name               string
	Image              string
	Command            []string
	Args               []string
	WorkingDirectory   string
	Replicas           int32
	ReplicasExplicit   bool
	Workload           WorkloadKind
	WorkloadExplicit   bool
	AllowStatefulScale bool
	Environment        []EnvironmentVariable
	Ports              []Port
	Mounts             []Mount
	ConfigMounts       []FileMount
	SecretMounts       []FileMount
	Dependencies       []Dependency
	HealthCheck        *HealthCheck
	Resources          ResourceRequirements
	Security           SecurityContext
	Exposure           Exposure
	Labels             map[string]string
	ReadOnly           bool
	Stdin              bool
	TTY                bool
	Hostname           string
	Restart            string
	Source             SourceRef
}

// ValueSource identifies where an environment value originated.
type ValueSource string

const (
	ValueFromEnvironment ValueSource = "environment"
	ValueFromEnvFile     ValueSource = "env_file"
)

// EnvironmentVariable is one resolved container environment entry.
type EnvironmentVariable struct {
	Name       string
	Value      string
	Sensitive  bool
	SourceKind ValueSource
	Source     SourceRef
}

// Protocol is a supported transport protocol.
type Protocol string

const (
	ProtocolTCP  Protocol = "TCP"
	ProtocolUDP  Protocol = "UDP"
	ProtocolSCTP Protocol = "SCTP"
)

// Port describes a container-facing application port.
type Port struct {
	Name          string
	ContainerPort int32
	PublishedPort *int32
	HostIP        string
	Protocol      Protocol
	InternalOnly  bool
	Source        SourceRef
}

// ServiceType is the requested Kubernetes Service type.
type ServiceType string

const (
	ServiceClusterIP    ServiceType = "ClusterIP"
	ServiceNodePort     ServiceType = "NodePort"
	ServiceLoadBalancer ServiceType = "LoadBalancer"
)

// Exposure contains explicit external-routing intent.
type Exposure struct {
	ServiceType ServiceType
	Ingress     bool
	IngressPort string
	Host        string
	TLSSecret   string
}

// VolumeKind identifies storage behavior independently of Kubernetes types.
type VolumeKind string

const (
	VolumePersistent VolumeKind = "persistent"
	VolumeBind       VolumeKind = "bind"
	VolumeEphemeral  VolumeKind = "ephemeral"
	VolumeMemory     VolumeKind = "memory"
)

// Volume is a project-scoped storage declaration.
type Volume struct {
	Name         string
	Kind         VolumeKind
	SourcePath   string
	Size         string
	StorageClass string
	External     bool
	Labels       map[string]string
	Source       SourceRef
}

// Mount attaches project storage to a service.
type Mount struct {
	VolumeName string
	Kind       VolumeKind
	SourcePath string
	TargetPath string
	ReadOnly   bool
	SubPath    string
	Source     SourceRef
}

// FileMount attaches a project config or secret to a service.
type FileMount struct {
	Name       string
	TargetPath string
	Mode       *int32
	Source     SourceRef
}

// ConfigFile is non-sensitive file content mounted through a ConfigMap.
type ConfigFile struct {
	Name       string
	SourcePath string
	TargetPath string
	Mode       *int32
	Content    []byte
	Source     SourceRef
}

// SecretFile is sensitive file content mounted through a Secret.
type SecretFile struct {
	Name       string
	SourcePath string
	TargetPath string
	Mode       *int32
	Content    []byte
	Source     SourceRef
}

// DependencyCondition is a supported dependency readiness condition.
type DependencyCondition string

const (
	DependencyStarted DependencyCondition = "started"
	DependencyHealthy DependencyCondition = "healthy"
)

// Dependency describes one service-level startup dependency.
type Dependency struct {
	Service   string
	Condition DependencyCondition
	Required  bool
	Port      *int32
	Source    SourceRef
}

// HealthCheck describes a normalized executable health operation.
type HealthCheck struct {
	Command     []string
	Interval    time.Duration
	Timeout     time.Duration
	StartPeriod time.Duration
	Retries     int32
	Disabled    bool
}

// ResourceRequirements contains normalized CPU and memory settings.
type ResourceRequirements struct {
	CPURequest    string
	CPULimit      string
	MemoryRequest string
	MemoryLimit   string
}

// SecurityContext contains portable numeric security settings.
type SecurityContext struct {
	RunAsUser              *int64
	RunAsGroup             *int64
	FSGroup                *int64
	FSGroupChangePolicy    string
	ReadOnlyRootFilesystem *bool
}
