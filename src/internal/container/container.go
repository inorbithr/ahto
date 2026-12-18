// Package container says whether the process runs inside a container, from the markers a
// container runtime leaves and with no command run. src/buildinfo (installed-by) and
// src/sandbox (the probe) both read it.
package container

import "os"

// Kind names the container the process runs in: "kubernetes" (KUBERNETES_SERVICE_HOST),
// "docker" (/.dockerenv), "podman" (/run/.containerenv), or "" when no marker is found.
func Kind() string {
	return Detect(os.Getenv, func(p string) bool { _, err := os.Stat(p); return err == nil })
}

// Detect is Kind with the environment and the file test given, so a test needs no container.
func Detect(env func(string) string, exists func(string) bool) string {
	switch {
	case env("KUBERNETES_SERVICE_HOST") != "":
		return "kubernetes"
	case exists("/.dockerenv"):
		return "docker"
	case exists("/run/.containerenv"):
		return "podman"
	}
	return ""
}
