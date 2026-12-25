package app

import "strings"

// duruoScheme is the URL scheme the system opens Duruo for. Alma's own,
// alma://, stays registered to an installed Alma; links with it are still
// understood when they are pasted or handed over, as are references inside
// a conversation (alma://thread/…/message/…), which are data the phone apps
// read too.
const duruoScheme = "duruo"

// ownLinkScheme reports whether scheme is Duruo's or Alma's.
func ownLinkScheme(scheme string) bool {
	return strings.EqualFold(scheme, duruoScheme) || strings.EqualFold(scheme, "alma")
}
