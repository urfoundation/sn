package validator

// The operator deletes attempt objects once their epoch's claim window has
// closed, 72 days after their upload (owner decision 55, 2026-12-12: "Fix
// validators, 63-day delete"; server controller/st_attempt_object_retention.go),
// once its st.yml attempt_object_expiry is on. An epoch's objects are
// uploaded from its start, so with 7-day epochs they are kept until at least
// 10 epochs after it begins. A validator reads the public objects of an epoch
// only within attemptObjectRetentionEpochs of the current one, which leaves
// two epochs of margin; an older epoch is checked from its retained local
// bytes, never uploaded again, and never read back.
const attemptObjectRetentionEpochs = 8

// Whether the operator may already have deleted epoch's public attempt
// objects, at the current settlement epoch.
func attemptObjectsPastRetention(epoch, current uint64) bool {
	return epoch < current && attemptObjectRetentionEpochs <= current-epoch
}
