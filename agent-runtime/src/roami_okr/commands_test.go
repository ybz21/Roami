package okrcommands

import "testing"

func TestPublicationCommandsAreNotAdvertised(t *testing.T) {
	for name := range Paths() {
		if len(name) >= len("swarm_publication_") && name[:len("swarm_publication_")] == "swarm_publication_" {
			t.Fatalf("retired publication command is still advertised: %s", name)
		}
	}
}
