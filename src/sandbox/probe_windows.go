package sandbox

// kernelName is empty on Windows: it has no native sandbox here (RFC 0061, section 6).
func kernelName() string { return "" }

func hostItems() []Item { return nil }
