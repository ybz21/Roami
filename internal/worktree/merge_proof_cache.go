package worktree

import "time"

const maxMergeProofEntries = 2048

// mergeProofKey pins patch-id merge proofs to immutable commit OIDs per repository.
// A force-push or rollback changes targetOID and naturally misses the cache.
type mergeProofKey struct {
	commonDir string
	headOID   string
	targetOID string
}

type mergeProof struct {
	merged      bool
	kind        string
	aheadUnique int
	at          time.Time
}

func (s *Service) lookupMergeProof(commonDir, headOID, targetOID string) (mergeProof, bool) {
	if commonDir == "" || headOID == "" || targetOID == "" {
		return mergeProof{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mergeProofs == nil {
		return mergeProof{}, false
	}
	proof, ok := s.mergeProofs[mergeProofKey{commonDir: commonDir, headOID: headOID, targetOID: targetOID}]
	return proof, ok
}

func (s *Service) storeMergeProof(commonDir, headOID, targetOID string, proof mergeProof) {
	if commonDir == "" || headOID == "" || targetOID == "" {
		return
	}
	proof.at = time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mergeProofs == nil {
		s.mergeProofs = make(map[mergeProofKey]mergeProof)
	}
	if len(s.mergeProofs) >= maxMergeProofEntries {
		// Evict the oldest half to bound memory without scanning on every write.
		cutoff := proof.at
		for _, item := range s.mergeProofs {
			if item.at.Before(cutoff) {
				cutoff = item.at
			}
		}
		mid := cutoff.Add(proof.at.Sub(cutoff) / 2)
		for key, item := range s.mergeProofs {
			if !item.at.After(mid) {
				delete(s.mergeProofs, key)
			}
		}
		if len(s.mergeProofs) >= maxMergeProofEntries {
			clear(s.mergeProofs)
		}
	}
	s.mergeProofs[mergeProofKey{commonDir: commonDir, headOID: headOID, targetOID: targetOID}] = proof
}
