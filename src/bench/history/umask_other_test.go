//go:build !unix

package history

func setUmask(m int) int { return m }
