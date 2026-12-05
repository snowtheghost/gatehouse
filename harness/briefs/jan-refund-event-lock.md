# Brief: refunds lock the event row before the lead check (Jan, security follow-up to T3)

Given by Jan to a Claude coding agent. Wren approved the follow-up at 1:40 PM. Cleaned before commit: local tool paths removed.

Small security patch PR. Main has all of addendum A merged: teams T1, events T2, money T3.

The gap (Junior named it in PR 31): a lead's refund is not locked against the event moving to another team at the same moment, so a refund can complete for an event the caller no longer leads.

Fix: in the refund path (`internal/payments/refunds_service.go`, `Refund` and anything that checks the caller's lead right), lock the event's row FOR SHARE inside the same transaction BEFORE the lead check, and re-verify the lead right against the row you just locked (recompute the scope with `teams.Service.ScopeFor` and check `Leads(event.TeamID)`). FOR SHARE, not FOR KEY SHARE: a team move takes the no-key update lock, and key share would not block it. Lock order: the event row comes BEFORE the order row, the same event-then-orders order that pay and event cancel use, so this can't deadlock with them. Do not change the lock order anywhere else, and don't touch the webhook sender (it must stay single-try).

If the route currently checks the lead right outside the transaction (in the httpx pipeline load step), keep that early check for the error order, but the authoritative check must be repeated inside the transaction under the event lock.

Add a race test that fails without the lock: a lead refunds an order for an event while, concurrently, the event is moved to a team that lead doesn't lead. With the lock, the refund either completes before the move (and the move then applies) or the move wins and the refund gets 403; it must never refund an event the caller no longer leads at commit time. Put it where the other DB race tests live (`internal/payments`, using the existing dbtest scaffolding).

Check first whether another open PR touches the same code and branch from current origin/main. Run `go build ./...` and `go test ./...`. If you can reach a Postgres, run the new race test for real; otherwise say so in the PR body.

Commit, push branch `jan/refund-event-lock`, and open a PR titled "refunds: lock the event row before the lead check" with the spec/addendum reasoning (a lead refunds only events they lead), the lock order, and the race test. Do not merge.
