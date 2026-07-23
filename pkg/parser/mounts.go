package parser

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

func (b *projectBuilder) parseMounts(path string, node *yaml.Node) []ir.Mount {
	if node == nil || node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		b.addError(path+".volumes", node, "must be a list")
		return nil
	}
	mounts := make([]ir.Mount, 0, len(node.Content))
	for index, item := range node.Content {
		fieldPath := fmt.Sprintf("%s.volumes[%d]", path, index)
		mount, valid := b.parseMount(fieldPath, item)
		if valid {
			mounts = append(mounts, mount)
		}
	}
	return mounts
}

func (b *projectBuilder) parseMount(path string, node *yaml.Node) (ir.Mount, bool) {
	if node.Kind == yaml.MappingNode {
		return b.parseLongMount(path, node)
	}
	value, valid := scalarString(node)
	if !valid {
		b.addError(path, node, "mount must be a string or mapping")
		return ir.Mount{}, false
	}
	parts := strings.Split(value, ":")
	if len(parts) > 3 {
		b.addError(path, node, "invalid short mount syntax")
		return ir.Mount{}, false
	}
	mount := ir.Mount{Kind: ir.VolumePersistent, Source: b.ref(path, node)}
	switch len(parts) {
	case 1:
		mount.TargetPath = parts[0]
	case 2, 3:
		mount.SourcePath = parts[0]
		mount.TargetPath = parts[1]
		if isBindSource(parts[0]) {
			mount.Kind = ir.VolumeBind
			b.warnBindMount(path, node)
		} else {
			mount.Kind = ir.VolumePersistent
			mount.VolumeName = parts[0]
		}
		if len(parts) == 3 {
			options := strings.Split(parts[2], ",")
			for _, option := range options {
				switch option {
				case "ro":
					mount.ReadOnly = true
				case "rw", "":
				default:
					b.warn("COMPOSE_VOLUME_OPTION_PARTIAL", path, node, fmt.Sprintf("mount option %q was skipped", option), "Configure the volume mount manually if required.")
				}
			}
		}
	}
	if !strings.HasPrefix(mount.TargetPath, "/") {
		b.addError(path, node, "container mount target must be an absolute path")
		return ir.Mount{}, false
	}
	return mount, true
}

func (b *projectBuilder) parseLongMount(path string, node *yaml.Node) (ir.Mount, bool) {
	targetNode, ok := mappingValue(node, "target")
	target, valid := scalarString(targetNode)
	if !ok || !valid || !strings.HasPrefix(target, "/") {
		b.addError(path+".target", node, "an absolute container target path is required")
		return ir.Mount{}, false
	}
	mount := ir.Mount{TargetPath: target, Kind: ir.VolumePersistent, Source: b.ref(path, node)}
	if typeNode, found := mappingValue(node, "type"); found {
		switch strings.ToLower(typeNode.Value) {
		case "volume":
			mount.Kind = ir.VolumePersistent
		case "bind":
			mount.Kind = ir.VolumeBind
			b.warnBindMount(path, typeNode)
		case "tmpfs":
			mount.Kind = ir.VolumeMemory
		default:
			b.warn("COMPOSE_VOLUME_TYPE_UNSUPPORTED", path+".type", typeNode, "unsupported mount type was skipped", "Use volume, bind, or tmpfs.")
			return ir.Mount{}, false
		}
	}
	if sourceNode, found := mappingValue(node, "source"); found {
		mount.SourcePath = sourceNode.Value
		if mount.Kind == ir.VolumePersistent {
			mount.VolumeName = sourceNode.Value
		}
	}
	if readOnlyNode, found := mappingValue(node, "read_only"); found {
		readOnly, err := scalarBool(readOnlyNode)
		if err != nil {
			b.addError(path+".read_only", readOnlyNode, err.Error())
		} else {
			mount.ReadOnly = readOnly
		}
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index]
		switch key.Value {
		case "type", "source", "target", "read_only":
		default:
			b.warn("COMPOSE_VOLUME_FIELD_PARTIAL", path+"."+key.Value, key, "mount option was skipped", "Configure the generated volume manually if required.")
		}
	}
	return mount, true
}

func (b *projectBuilder) warnBindMount(path string, node *yaml.Node) {
	b.warn("COMPOSE_BIND_MOUNT_PARTIAL", path, node, "bind mount is recorded but will be rejected by the default translation policy", "Use a named volume or explicitly opt in to hostPath behavior.")
}

func isBindSource(value string) bool {
	return filepath.IsAbs(value) || strings.HasPrefix(value, ".") || strings.HasPrefix(value, "~")
}

func (b *projectBuilder) parseFileMounts(path string, node *yaml.Node) []ir.FileMount {
	if node == nil || node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		b.addError(path, node, "must be a list")
		return nil
	}
	mounts := make([]ir.FileMount, 0, len(node.Content))
	for index, item := range node.Content {
		fieldPath := fmt.Sprintf("%s[%d]", path, index)
		mount := ir.FileMount{Source: b.ref(fieldPath, item)}
		if item.Kind == yaml.ScalarNode {
			mount.Name = item.Value
		} else if item.Kind == yaml.MappingNode {
			sourceNode, found := mappingValue(item, "source")
			if !found || strings.TrimSpace(sourceNode.Value) == "" {
				b.addError(fieldPath+".source", item, "required non-empty source is missing")
				continue
			}
			mount.Name = sourceNode.Value
			if targetNode, ok := mappingValue(item, "target"); ok {
				mount.TargetPath = targetNode.Value
			}
			if modeNode, ok := mappingValue(item, "mode"); ok {
				mode, err := strconv.ParseInt(modeNode.Value, 0, 32)
				if err != nil || mode < 0 || mode > 0o777 {
					b.addError(fieldPath+".mode", modeNode, "must be a file mode between 0 and 0777")
				} else {
					parsed := int32(mode)
					mount.Mode = &parsed
				}
			}
			for fieldIndex := 0; fieldIndex+1 < len(item.Content); fieldIndex += 2 {
				key := item.Content[fieldIndex]
				if key.Value != "source" && key.Value != "target" && key.Value != "mode" {
					b.warn("COMPOSE_FILE_MOUNT_PARTIAL", fieldPath+"."+key.Value, key, "file ownership option was skipped", "Set ownership through pod security context or image behavior.")
				}
			}
		} else {
			b.addError(fieldPath, item, "must be a name or mapping")
			continue
		}
		mounts = append(mounts, mount)
	}
	return mounts
}
