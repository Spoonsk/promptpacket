// Value-free error type for the thin npm wrapper. Messages describe the
// failure category and public artifact names only; prompts never pass through
// this wrapper (it only resolves, verifies and execs the release binary).
export class WrapperError extends Error {
  constructor(message) {
    super(message);
    this.name = 'WrapperError';
  }
}
