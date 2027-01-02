//go:build arm64

package guestinit

import _ "embed"

//go:embed guest-init-linux-arm64.gz
var guestInitLinuxARM64GZ []byte

func init() {
	embeddedCompressedPayloads["arm64"] = guestInitLinuxARM64GZ
}
