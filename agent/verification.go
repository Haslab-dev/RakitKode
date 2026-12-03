package agent

// trackVerificationState updates whether files were edited since the last
// build/test verification command ran in the current turn.
func trackVerificationState(calls []ContentBlock, failures int, edited bool) bool {
	for _, c := range calls {
		switch c.Name {
		case "write", "edit", "multi_edit", "apply_patch", "delete", "write_file", "edit_file":
			if failures == 0 {
				edited = true
			}
		case "bash", "python_eval", "run_validation":
			edited = false
		}
	}
	return edited
}
