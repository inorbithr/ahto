package cli

import (
	"fmt"

	"github.com/inorbithr/ahto/src/protocol/clientidem"
)

// idemFlag is --idempotency-key, and AHTO_IDEMPOTENCY_KEY. The key, the retries and the
// replay note are src/protocol/clientidem, set on the one dial (gatewayConn).
const idemFlag = "idempotency-key"

// notesMeta is where the root command's Metadata holds the run's clientidem.Notes, for the
// code that prints with a cmd and no context (printRecords).
const notesMeta = "ahto.callnotes"

// checkIdemKey refuses a key the gateway would not take, before any call is made.
func checkIdemKey(k string) error {
	return clientidem.CheckKey(k, fmt.Sprintf("--%s (or %sIDEMPOTENCY_KEY)", idemFlag, EnvPrefix))
}
