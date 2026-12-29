package templates

// ClipartAccountView is the FreeSVG connection an admin is allowed to see.
// It has no token and no password.
type ClipartAccountView struct {
	Connected    bool
	Email        string
	ExpiresLabel string
}
