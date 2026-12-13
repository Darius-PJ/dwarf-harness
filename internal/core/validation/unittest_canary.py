import os
import unittest


class DwarfCanaryV1(unittest.TestCase):
    def test_dwarf_canary_v1(self):
        self.fail('DWARF_UNITTEST_CANARY_V1:<nonce>:' + str(os.getpid()))
