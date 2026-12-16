package agentlifecycle

import sessionrecovery "github.com/ybz21/Roami/internal/session/recovery"

// Local process evidence cannot travel with a copied database or another boot/namespace.
func HostProof() string {
	return sessionrecovery.HostProof()
}

func DirectoryProof(directory string) string {
	return sessionrecovery.DirectoryProof(directory)
}
