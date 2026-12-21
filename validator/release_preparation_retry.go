// Preparation and transport share one traversal of original error edges.
package validator

// Parallel operators can wait for different parts of the same preparation.
// Exact cut leaves grant no transport authority; every other cause retains its
// reader's complete verdict over one traversal of the whole graph.
func classifyReleasePreparationRetry(err error) (retryable, transport bool) {
	return newReleaseRetryClassification(false).classify(err, releaseRetryMode{preparation: true})
}
