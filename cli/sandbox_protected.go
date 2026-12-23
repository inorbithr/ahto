package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/config"
)

// pathSetting reports a setting whose value names a file or folder, by its own name.
func pathSetting(name string) bool {
	for _, end := range []string{"file", "path", "dir", "directory"} {
		if name == end || strings.HasSuffix(name, "_"+end) {
			return true
		}
	}
	return false
}

// openPaths are the path settings that name no file of ahto's own: a path in a URL or
// inside a repository. Every other path setting is protected.
var openPaths = []string{
	"lake.git.credentials.*.path",
	"protocol.surfaces.*.path",
}

// publicPaths are the path settings that name a certificate: a program may read it, as it
// does those of the system in the same folder, and may not change it.
var publicPaths = []string{
	"agents.dispatch.peers.*.ca_file",
	"protocol.tls.cert_file",
}

// pathSettings calls found for every path setting under v that has a value. key is
// dotted, with "*" for the name of a map entry or the place in a list.
func pathSettings(v reflect.Value, key, name string, found func(key, value string)) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			pathSettings(v.Elem(), key, name, found)
		}
	case reflect.Struct:
		if a, ok := reflect.TypeAssert[adapters.Settings](v); ok {
			for _, n := range a.Names() {
				e, _ := a.Entry(n)
				pathSettings(reflect.ValueOf(e.Options), key+".*", "", found)
			}
			return
		}
		for f, fv := range v.Fields() {
			tag, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			switch {
			case !f.IsExported() || tag == "-":
			case strings.Contains(opts, "inline"):
				pathSettings(fv, key, name, found)
			default:
				if tag == "" {
					tag = strings.ToLower(f.Name)
				}
				pathSettings(fv, strings.TrimPrefix(key+"."+tag, "."), tag, found)
			}
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			pathSettings(it.Value(), key+".*", name, found)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			pathSettings(v.Index(i), key+".*", name, found)
		}
	case reflect.String:
		if s := v.String(); s != "" && pathSetting(name) {
			found(key, s)
		}
	}
}

// protectedPaths are what no sandboxed program reads or writes, besides the data folder:
// what the settings name, the files variables name, and ahto's saved settings. public are
// the certificates among them (publicPaths), which it may read. A file that is both, such as
// one with a certificate and its key, is in both and so is not read.
func protectedPaths(cfg Settings, env config.Environment) (none, public []string) {
	add := func(out *[]string, p string) {
		// A database that is only in memory and an address are no file.
		if p == "" || strings.HasPrefix(p, ":") || strings.Contains(p, "://") {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			*out = append(*out, abs)
		}
	}
	pathSettings(reflect.ValueOf(&cfg), "", "", func(key, value string) {
		if slices.Contains(openPaths, key) {
			return
		}
		// The node's own files are named from its folder.
		if strings.HasPrefix(key, "p2p.") && !filepath.IsAbs(value) && cfg.P2P.Dir != "" {
			value = filepath.Join(cfg.P2P.Dir, value)
		}
		if slices.Contains(publicPaths, key) {
			add(&public, value)
			return
		}
		add(&none, value)
	})
	for _, n := range cfg.P2P.Networks {
		add(&none, filepath.Dir(cfg.P2P.KeyPath(n)))
		for _, f := range cfg.P2P.Files(n) {
			add(&none, f.Path)
		}
	}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, EnvPrefix) && (strings.HasSuffix(k, "_CERT_FILE") || strings.HasSuffix(k, "_CA_FILE")):
			add(&public, v)
		case k == envCASDir || strings.HasPrefix(k, EnvPrefix) && strings.HasSuffix(k, "_FILE"):
			add(&none, v)
		}
	}
	add(&none, SavedFile(EnvPrefix, env))
	slices.Sort(none)
	slices.Sort(public)
	return slices.Compact(none), slices.Compact(public)
}
