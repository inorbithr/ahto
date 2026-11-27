package protocol

// The metadata the gateway sends a backend about its caller, and the header a backend
// answers with to set or clear the caller's session. The gateway forwards no metadata of
// its own callers, so a backend reads these only as the gateway wrote them.
const (
	MDSession    = "ahto-session-id"  // hex SHA-256 of the caller's session secret
	MDOrigin     = "ahto-origin"      // the browser's Origin, empty for other clients
	MDPerson     = "ahto-person"      // the person the gateway authorized, empty for none
	MDClient     = "ahto-client"      // the caller's User-Agent
	MDSetSession = "ahto-set-session" // a new session secret in hex; empty clears it
)
