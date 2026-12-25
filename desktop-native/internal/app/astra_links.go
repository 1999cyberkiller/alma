package app

import "strings"

// astraScheme is the URL scheme the system opens Astra for. Alma's own,
// alma://, stays registered to an installed Alma; links with it are still
// understood when they are pasted or handed over, as are references inside
// a conversation (alma://thread/…/message/…), which are data the phone apps
// read too.
const astraScheme = "astra-app"

// ownLinkScheme reports whether scheme is Astra's or Alma's.
func ownLinkScheme(scheme string) bool {
	return strings.EqualFold(scheme, astraScheme) || strings.EqualFold(scheme, "alma")
}
