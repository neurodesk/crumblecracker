//go:build amd64

package guestinit

import _ "embed"

//go:embed guest-init-linux-amd64.gz
var guestInitLinuxAMD64GZ []byte

func init() {
	embeddedCompressedPayloads["amd64"] = guestInitLinuxAMD64GZ
}
