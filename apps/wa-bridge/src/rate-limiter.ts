/** Sliding-window limiter: at most `max` hits per `windowMs`. */
export class RateLimiter {
  private readonly hits: number[] = [];

  constructor(
    private readonly max: number,
    private readonly windowMs: number,
    private readonly now: () => number = Date.now,
  ) {}

  /** Records a hit and returns true, or returns false (and records nothing) when over the limit. */
  tryAcquire(): boolean {
    const t = this.now();
    while (this.hits.length > 0 && (this.hits[0] as number) <= t - this.windowMs) {
      this.hits.shift();
    }
    if (this.hits.length >= this.max) {
      return false;
    }
    this.hits.push(t);
    return true;
  }

  /** Milliseconds until the next hit would be accepted (0 when one is accepted now). */
  retryAfterMs(): number {
    const t = this.now();
    const live = this.hits.filter((h) => h > t - this.windowMs);
    if (live.length < this.max) {
      return 0;
    }
    return (live[0] as number) + this.windowMs - t;
  }
}
