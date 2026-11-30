package advisory

import "github.com/inorbithr/ahto/src/internal/httpcache"

// source is the cached download of f under the feed directory (src/internal/httpcache).
func source(f Feed) httpcache.Source {
	return httpcache.Source{Name: f.Name, URL: f.URL, Mirror: f.Mirror, Agent: "ahto-advisory-sync"}
}
