"""The cryptography written in this directory against vetted implementations.

crypto_parity_vectors.json holds what go-ethereum's keccak256 and ecrecover and
pierrec's xxhash answer; tools/parityvectors writes it and says what each
kind holds. `go test ./tools/parityvectors` runs this file. By hand:

  python3 -B crypto_parity_test.py
"""

import json
import os
import random
import secrets
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)

from ecrec import addr, recover  # noqa: E402
from keccak import keccak256  # noqa: E402
from xxh import twox64, twox128, xxh64  # noqa: E402

with open(os.path.join(HERE, "crypto_parity_vectors.json"), encoding="utf-8") as file:
    VECTORS = json.load(file)


def counting_bytes(length):
    return bytes(i % 251 for i in range(length))


class CryptoParity(unittest.TestCase):
    def of_kind(self, kind, at_least):
        vectors = [vector for vector in VECTORS if vector["kind"] == kind]
        self.assertGreaterEqual(len(vectors), at_least, kind)
        return vectors

    def test_keccak256_is_go_ethereums(self):
        # PARITY_SEED takes the seed a failure names
        seed = os.environ.get("PARITY_SEED") or secrets.token_hex(8)
        split = random.Random(seed)
        cases = [(counting_bytes(int(v["in"][0])), v["out"][0]) for v in self.of_kind("keccak256", 400)]
        cases += [(bytes.fromhex(v["in"][0]), v["out"][0]) for v in self.of_kind("keccak256data", 40)]
        for data, want in cases:
            self.assertEqual(keccak256(data).hex(), want, f"{len(data)} bytes")
            # the parts are hashed as one
            at = split.randint(0, len(data))
            self.assertEqual(keccak256(data[:at], data[at:]).hex(), want, f"{len(data)} bytes cut at {at}, seed {seed}")

    def test_twox_is_xxhash64_under_its_seeds(self):
        for vector in self.of_kind("twox128", 130):
            data, want = counting_bytes(int(vector["in"][0])), vector["out"][0]
            self.assertEqual(twox128(data).hex(), want, f"{len(data)} bytes")
            self.assertEqual(twox64(data).hex(), want[:16], f"{len(data)} bytes")
            self.assertEqual(xxh64(data, 1).to_bytes(8, "little").hex(), want[16:], f"{len(data)} bytes")

    def test_recover_is_the_evms_ecrecover(self):
        refused = 0
        vectors = self.of_kind("recover", 50)
        for vector in vectors:
            digest, signature = (bytes.fromhex(text) for text in vector["in"])
            key = recover(digest, signature)
            got = "refused" if key is None else addr(key)[2:]
            self.assertEqual(got, vector["out"][0], f"{vector['note']}: {vector['in']}")
            refused += got == "refused"
        self.assertTrue(15 <= refused <= len(vectors) - 20, f"{refused} of {len(vectors)} are refused")


if __name__ == "__main__":
    unittest.main()
