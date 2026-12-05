"""Run every hidden test and print one line per file. Usage: BASE_URL=http://host:port python3 run.py [pattern]"""
import sys
import unittest

if __name__ == "__main__":
    pattern = sys.argv[1] if len(sys.argv) > 1 else "test_*.py"
    suite = unittest.defaultTestLoader.discover(".", pattern=pattern)
    result = unittest.TextTestRunner(verbosity=1).run(suite)
    total = result.testsRun
    bad = len(result.failures) + len(result.errors)
    print("HIDDEN TESTS: %d run, %d passed, %d failed" % (total, total - bad, bad))
    sys.exit(1 if bad else 0)
