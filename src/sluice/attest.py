"""Proof that a commit went through blinded review.

The orchestrator signs what the reviewers approved: this tree, on this parent, with these
trailers. The queue refuses anything else, so an agent that pushes straight to submit/ gets
nowhere, and neither does one that edits an approved commit.
"""

import hashlib
import hmac
import json
import os
from collections.abc import Mapping

KEY = "SLUICE_ATTEST_KEY"
SEAL = "Sluice-Attest"
SIGNED = ("Sluice-Task", "Sluice-Project", "Sluice-Priority", "Sluice-Rounds")


def key() -> bytes:
    value = os.environ.get(KEY, "").strip()
    if len(value) < 32:
        raise RuntimeError(f"{KEY} is not set. Make one with `sluice keygen`.")
    return value.encode()


def sign(secret: bytes, tree: str, parent: str, trailers: Mapping[str, str]) -> str:
    payload = json.dumps([tree, parent, *(trailers[name] for name in SIGNED)]).encode()
    return hmac.new(secret, payload, hashlib.sha256).hexdigest()


def verify(secret: bytes, tree: str, parent: str, trailers: Mapping[str, str]) -> bool:
    if any(name not in trailers for name in (*SIGNED, SEAL)):
        return False
    return hmac.compare_digest(sign(secret, tree, parent, trailers), trailers[SEAL])
