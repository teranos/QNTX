// Package identity provides ASUID generation for all QNTX components.
//
// This is the single entry point for identity generation. Implementation
// dispatches to Rust WASM (qntxwasm build tag).
//
// Usage:
//
//	asuid, err := identity.GenerateASUID("AS", subject, predicate, context)
//	jobID, err := identity.GenerateJobID(handlerName, source)
//	execID, err := identity.GenerateExecutionID()
package identity

import errors "github.com/teranos/sacred-error"

// GenerateASUID generates an Attestation System Unique ID with the given prefix.
// Prefix is typically "AS" for attestations.
func GenerateASUID(prefix, subject, predicate, context string) (string, error) {
	return generateASUID(prefix, subject, predicate, context)
}

// GenerateASUIDWithRetry generates an ASUID, retrying up to 10 times if
// checkExists returns true (collision detected).
func GenerateASUIDWithRetry(prefix, subject, predicate, context string, checkExists func(string) bool) (string, error) {
	const maxRetries = 10
	for i := 0; i < maxRetries; i++ {
		id, err := generateASUID(prefix, subject, predicate, context)
		if err != nil {
			return "", errors.Wrapf(err, "ASUID generation attempt %d/%d for %s/%s/%s", i+1, maxRetries, subject, predicate, context)
		}
		if !checkExists(id) {
			return id, nil
		}
	}
	return "", errors.Newf("ASUID collision after %d retries for %s/%s/%s", maxRetries, subject, predicate, context)
}

// GenerateTypeID generates a compact type ASUID (TY prefix).
// Format: TY-COMMIT-7K4M3B9X
func GenerateTypeID(typeName string) (string, error) {
	return generateCompactASUID("TY", typeName)
}

// GenerateUserID generates a User ASUID (US prefix), ADR-031.
// Format: US-TIM-7K4M3B9X. The name segment is a snapshot taken at minting and
// the suffix is what makes it unique, so renaming does not re-identify anyone.
func GenerateUserID(name string) (string, error) {
	return generateCompactASUID("US", name)
}

// 「[Fable 5.2] GenerateHumanID generates a Human ASUID (HU prefix). Format: HU-TIM-7K4M3B9X.」
// 「[Fable 5.2] As a User's, the name segment is a snapshot taken at minting and the suffix」
// 「[Fable 5.2] is what makes it unique: a human known by another name is the same human.」
func GenerateHumanID(name string) (string, error) {
	return generateCompactASUID("HU", name)
}

// GenerateJobID generates a Job ASUID (JB prefix).
func GenerateJobID(jobType, source string) (string, error) {
	return generateASUID("JB", jobType, "process", source)
}

// GenerateRandomID generates a random ID of the given length using the QNTX alphabet.
func GenerateRandomID(length int) (string, error) {
	return generateRandomID(length)
}

// GenerateExecutionID generates a Pulse Execution ID (PX prefix). On a build
// without qntxwasm this fails; an execution recorded under "" is not tracked.
func GenerateExecutionID() (string, error) {
	return generateASUID("PX", "execution", "id", "pulse")
}
