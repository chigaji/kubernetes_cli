package parser

var supportedTopLevelFields = setOf(
	"name", "services", "volumes", "configs", "secrets", "networks", "labels", "version",
)

var supportedServiceFields = setOf(
	"image", "command", "entrypoint", "working_dir", "deploy", "ports", "expose",
	"environment", "env_file", "volumes", "depends_on", "healthcheck", "labels",
	"configs", "secrets", "user", "read_only", "stdin_open", "tty", "restart",
	"hostname", "tmpfs",
)

var unsupportedServiceFields = setOf(
	"build", "cgroup_parent", "pid", "ipc", "uts", "runtime", "isolation", "privileged",
	"devices", "device_cgroup_rules", "cap_add", "cap_drop", "sysctls", "ulimits",
	"oom_kill_disable", "oom_score_adj", "shm_size", "links", "external_links",
	"network_mode", "dns", "dns_search", "dns_opt", "extra_hosts", "mac_address",
	"domainname", "scale", "extends", "profiles", "logging", "develop", "container_name",
	"stop_signal", "stop_grace_period", "platform", "pull_policy", "init",
)

var partialServiceFields = setOf(
	"command", "entrypoint", "healthcheck", "restart", "depends_on", "tmpfs", "user",
	"hostname", "read_only", "ports", "volumes",
)

func setOf(values ...string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}
