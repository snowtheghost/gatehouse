"""Run every hidden test and print one honest line. Usage: BASE_URL=http://host:port python3 run.py [pattern ...]

A class or module fixture that fails (setUpClass, setUpModule) stops its tests from running at all.
Those are reported as "blocked", never subtracted from the tests that did run."""
import sys
import unittest

if __name__ == "__main__":
    patterns = sys.argv[1:] or ["test_*.py"]
    suite = unittest.TestSuite(unittest.defaultTestLoader.discover(".", pattern=p) for p in patterns)
    planned = suite.countTestCases()
    result = unittest.TextTestRunner(verbosity=1).run(suite)
    fixture_errors = [e for e in result.errors if type(e[0]).__name__ == "_ErrorHolder"]
    test_errors = len(result.errors) - len(fixture_errors)
    failed = len(result.failures) + test_errors
    skipped = len(result.skipped)
    passed = result.testsRun - failed - skipped
    blocked = planned - result.testsRun
    print("HIDDEN TESTS: %d planned, %d run, %d passed, %d failed, %d skipped, %d blocked by %d failed fixture(s)"
          % (planned, result.testsRun, passed, failed, skipped, blocked, len(fixture_errors)))
    sys.exit(1 if (failed or blocked) else 0)
