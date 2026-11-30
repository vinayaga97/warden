/**
 * Map provider/infra errors to messages safe to show users: actionable, and
 * never leaking stack traces or internals. Details go to logs instead.
 */
export function userFacingError(err: unknown): string {
  const m = err instanceof Error ? `${err.message} ${String((err as { cause?: unknown }).cause ?? "")}` : String(err);
  if (/4006|daily free allocation|neurons/i.test(m)) {
    return "Workers AI's daily free allowance for this account is used up. It resets daily; upgrading to Workers Paid removes the cap.";
  }
  if (/\b429\b|rate.?limit|capacity/i.test(m)) return "The model is busy right now (rate limited). Please try again in a moment.";
  if (/timeout|timed out|abort/i.test(m)) return "The model took too long to respond. Please try again.";
  return "The model call failed. Please try again; if it keeps happening, check the Worker logs.";
}
