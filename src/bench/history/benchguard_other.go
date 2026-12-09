//go:build !unix

package history

// ownedOrWritable cannot tell on this platform; fix runs are refused there anyway (ErrLinuxOnly).
func ownedOrWritable(string) string { return "" }
