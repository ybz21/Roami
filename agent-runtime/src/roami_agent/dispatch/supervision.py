"""Back off failed background iterations while allowing task cancellation."""


def failure_delay(logger, label, delay, interval):
    delay = min(max(1, delay * 2, min(interval, 5)), 60)
    logger.exception("%s failed; retrying in %g seconds", label, delay)
    return delay
