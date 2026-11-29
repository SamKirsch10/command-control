// Package inventory holds inventory logic shared by the service layer and
// the execution engine.
package inventory

import "github.com/samkirsch10/command-control/internal/store"

// Effective resolves a node's connection settings (D-067): the node's own
// values win over the inventory's defaults, and the username finally falls
// back to the credential's. creds maps credential IDs to credentials.
func Effective(n store.Node, inv store.Inventory, creds map[string]store.Credential) (username string, port int, cred *store.Credential) {
	port = inv.DefaultPort
	if n.Port != nil {
		port = *n.Port
	}
	credID := inv.DefaultCredentialID
	if n.CredentialID != nil {
		credID = n.CredentialID
	}
	if credID != nil {
		if c, ok := creds[*credID]; ok {
			cred = &c
		}
	}
	username = n.Username
	if username == "" {
		username = inv.DefaultUsername
	}
	if username == "" && cred != nil {
		username = cred.Fields["username"]
	}
	return username, port, cred
}
