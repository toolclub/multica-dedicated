package workflows

import "fmt"

func ReviewWakeupMarker(op WorkflowOperation) string {
	// The first dispatch retains its existing durable round receipt. A new
	// same-round authorization has a distinct receipt without rearming the first.
	if op.DispatchEpoch > 1 {
		return fmt.Sprintf("[seeyon-workflow-review:%s:%s:%d:%d]", str(op.DocumentID), op.NodeID, op.Round, op.DispatchEpoch)
	}
	return fmt.Sprintf("[seeyon-workflow-review:%s:%s:%d]", str(op.DocumentID), op.NodeID, op.Round)
}

func reviewExcerpt(text string) string {
	runes := []rune(text)
	if len(runes) > 600 {
		return string(runes[:600]) + "..."
	}
	return text
}

func ReviewWakeupInstruction(op WorkflowOperation) string {
	instruction := fmt.Sprintf("%s\nWorkflow delivery needs review. Reference %s; node %s (%s); round %d; child Issue %s.\nFirst check the latest execution. Proceed only if this is the current round and the node state is review. Otherwise stop without a transition or further evidence reads. For a current review, verify the child Issue's relevant comments, attachments and run outputs against the confirmed requirements. A completed run alone is not business acceptance.\nExpected deliverable: %s\nAcceptance criteria: %s\n", ReviewWakeupMarker(op), str(op.DocumentID), op.NodeID, op.Node.Title, op.Round, str(op.IssueID), reviewExcerpt(op.Node.Deliverable), reviewExcerpt(op.Node.Acceptance))
	if op.Node.RequiresConfirmation {
		return instruction + "Check the parent and child Issue for a workspace member's approval of this delivery or explicit request to review it. If a member approved this version, or delegated review to you and the criteria are met, submit acceptance for the current round and read back the successor state. If approval or delegation is missing or the delivery changed, identify what needs review."
	}
	return instruction + "After inspecting the evidence, use the workflow acceptance operation for this exact node and current round, or report the specific deficiency and propose rework. Do not fabricate completion, create replacement Issues, or manually release downstream nodes."
}
