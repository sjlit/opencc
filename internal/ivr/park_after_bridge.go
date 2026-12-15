package ivr

// parkAfterBridgeVariable is the FreeSWITCH channel variable that keeps a
// parked caller leg alive when an external uuid_bridge ends. Without it, the
// park application returns as soon as the other leg hangs up and dialplan
// falls through, destroying the caller before wait_bridge_end can continue.
const parkAfterBridgeVariable = "park_after_bridge"

// armParkAfterBridge marks the caller leg to be re-parked after the bridge
// ends. Queue and transfer call it before they start a bridge whose success
// path continues in wait_bridge_end, so a bridge ending between nodes cannot
// win the race.
func armParkAfterBridge(run *Run) error {
	return run.Session().SetVar(run, parkAfterBridgeVariable, "true")
}

// disarmParkAfterBridge clears the marker once post-bridge processing starts
// or the flow no longer needs it. Failure is logged only: the call may already
// be gone, and clearing must never break the node that is finishing.
func disarmParkAfterBridge(run *Run) {
	if err := run.Session().ClearVar(run, parkAfterBridgeVariable); err != nil {
		run.Warn("clear park_after_bridge failed", "error", err)
	}
}
