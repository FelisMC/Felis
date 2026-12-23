package build

import (
	"strconv"
	"strings"
)

// Build Jobs have no internet egress; mirror every required tool into the platform registry.
type Tool struct {
	Name string
	// Source is the upstream reference; executor images are pinned by index digest, the DBs follow their tag.
	Source string
	Mirror string // repository:tag inside the platform registry
}

var Tools = []Tool{
	{Name: "kaniko", Source: "gcr.io/kaniko-project/executor:v1.24.0@sha256:4e7a52dd1f14872430652bb3b027405b8dfd17c4538751c620ac005741ef9698", Mirror: "mirror/kaniko-executor:v1.24.0"},
	{Name: "trivy", Source: "ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36", Mirror: "mirror/trivy:0.77.0"},
	{Name: "trivy-db", Source: "mirror.gcr.io/aquasec/trivy-db:2", Mirror: "mirror/trivy-db:2"},
	{Name: "trivy-java-db", Source: "mirror.gcr.io/aquasec/trivy-java-db:1", Mirror: "mirror/trivy-java-db:1"},
}

func tool(name string) Tool {
	for _, t := range Tools {
		if t.Name == name {
			return t
		}
	}
	panic("build: unknown tool " + name)
}

// toolRef is where a build reads tool name: its registry mirror, or the upstream source when registry is empty.
func toolRef(registry, name string) string {
	t := tool(name)
	if registry == "" {
		return t.Source
	}
	return strings.TrimSuffix(registry, "/") + "/" + t.Mirror
}

// ToolRefs returns the kaniko and trivy images and the two Trivy DB repositories a build reads, after defaults; the registry pruner keeps them.
func (c Config) ToolRefs() []string {
	c = c.withDefaults()
	return []string{c.KanikoImage, c.TrivyImage, c.TrivyDBRepository, c.TrivyJavaDBRepository}
}

// Mirror digest-pinned Java runtimes alongside tools; protect mirror repositories from pruning.
var RuntimeImages = []Tool{
	{Name: "runtime-java8", Source: "docker.io/library/eclipse-temurin:8-jre@sha256:cba57bb506447fab0e462a01b9ef71b511a0c5cd182c5b05834702daa23cebff", Mirror: "mirror/eclipse-temurin:8-jre"},
	{Name: "runtime-java17", Source: "docker.io/library/eclipse-temurin:17-jre@sha256:7b3f930567d8ba7b2abb76dda6a57a4ee8d626e561358e59913dd10a86284acf", Mirror: "mirror/eclipse-temurin:17-jre"},
	{Name: "runtime-java21", Source: "docker.io/library/eclipse-temurin:21-jre@sha256:29a28010cbba870b62ada5c495c258393aef8476c9ba886059de4901024bbd6b", Mirror: "mirror/eclipse-temurin:21-jre"},
	{Name: "runtime-java25", Source: "docker.io/library/eclipse-temurin:25-jre@sha256:daac5882d913911e9e6a8636545b89fa774963a97a2f18f57825d288246ff15a", Mirror: "mirror/eclipse-temurin:25-jre"},
}

// RuntimeImageRef is the platform registry reference of the runtime image for a Java major version, or "" if none.
func RuntimeImageRef(registry string, java int) string {
	name := "runtime-java" + strconv.Itoa(java)
	for _, t := range RuntimeImages {
		if t.Name == name {
			return strings.TrimSuffix(registry, "/") + "/" + t.Mirror
		}
	}
	return ""
}
