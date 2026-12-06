package signin

import "strings"

// allowedEmail reports whether email belongs to exactly the allowed domain, e.g. "kthais.com".
// Email addresses compare case-insensitively: ADA@KTHAIS.COM is allowed. Only the domain itself counts,
// not lookalikes or subdomains: the part after the @ must equal the domain as a whole, never just end with it.
func allowedEmail(email, domain string) bool {
	if strings.Count(email, "@") != 1 {
		return false
	}
	local, dom, _ := strings.Cut(email, "@")
	return local != "" && strings.EqualFold(dom, domain)
}
