//go:build !unix && !windows

package diskfree

func usage(string) (total, free uint64, ok bool) { return 0, 0, false }
