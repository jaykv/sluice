import sys

from proofs import limiter, queue
from sluice.prove import report

sys.exit(report([*limiter.CLAIMS, *queue.CLAIMS]))
