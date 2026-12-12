"""Integration tests for the PR regression proof check using tiny Go repositories."""

import importlib.util
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("regression_proof.py")


class RegressionProofTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.write("go.mod", "module example.test/proof\n\ngo 1.25.0\n")
        self.write("value.go", "package proof\nfunc Value() int { return 1 }\n")
        self.git("init", "-q")
        self.git("add", ".")
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "base")
        self.base = self.git("rev-parse", "HEAD").strip()

    def write(self, name, contents):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(contents)

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.root, text=True)

    def regression(self, body):
        self.write("value_test.go", 'package proof\nimport "testing"\n'
                   'func TestRegressionValue(t *testing.T) { ' + body + ' }\n')
        self.git("add", ".")

    def proof(self):
        return subprocess.run([sys.executable, str(SCRIPT), self.base],
                              cwd=self.root, text=True, capture_output=True,
                              env={**os.environ, "GOWORK": "off"}, timeout=90)

    def test_rejects_test_passing_on_base(self):
        self.regression('if Value() != 1 { t.Fatal("wrong value") }')
        result = self.proof()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("passes on base", result.stderr)

    def test_rejects_unclassified_new_test(self):
        self.write("value_test.go", 'package proof\nimport "testing"\n'
                   'func TestValue(t *testing.T) {}\n')
        self.git("add", ".")
        result = self.proof()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("unclassified new test", result.stderr)

    def test_allows_explicit_feature_test(self):
        self.write("value_test.go", 'package proof\nimport "testing"\n'
                   'func TestFeatureNewValue(t *testing.T) { '
                   'if NewValue() != 2 { t.Fatal("wrong value") } }\n')
        self.write("value.go", "package proof\nfunc NewValue() int { return 2 }\n")
        self.git("add", ".")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("No new TestRegression", result.stdout)

    def test_accepts_assertion_failure_on_base(self):
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("proved", result.stdout)

    def test_rejects_skipped_test(self):
        self.regression('t.Skip("not a proof")')
        result = self.proof()
        self.assertEqual(result.returncode, 1)
        self.assertIn("did not pass on head", result.stderr)

    def test_rejects_build_failure_on_base(self):
        self.regression('if NewValue() != 2 { t.Fatal("wrong value") }')
        self.write("value.go", "package proof\nfunc NewValue() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 1)
        self.assertIn("not an assertion failure on base", result.stderr)

    def test_proves_regression_beside_feature_test_of_new_api(self):
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        self.write("feature_test.go", 'package proof\nimport "testing"\n'
                   'func TestFeatureNewValue(t *testing.T) { '
                   'if NewValue() != 3 { t.Fatal("wrong value") } }\n')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n"
                   "func NewValue() int { return 3 }\n")
        self.git("add", ".")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("TestRegressionValue proved", result.stdout)
        self.assertIn("other test files from base", result.stdout)

    def test_retry_uses_base_versions_of_other_test_files(self):
        self.write("helper_test.go", "package proof\nfunc want() int { return 2 }\n")
        self.git("add", ".")
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "helper")
        self.base = self.git("rev-parse", "HEAD").strip()
        self.regression('if Value() != want() { t.Fatal("wrong value") }')
        self.write("helper_test.go", "package proof\nfunc want() int { return 2 }\n"
                   "var _ = NewValue()\n")
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n"
                   "func NewValue() int { return 3 }\n")
        self.git("add", ".")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("TestRegressionValue proved", result.stdout)

    def test_no_regressions(self):
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("No new TestRegression", result.stdout)

    def test_module_migration_preserves_existing_test_identity(self):
        self.write("value_test.go", 'package proof\nimport "testing"\n'
                   'func TestExistingValue(t *testing.T) {}\n')
        self.git("add", ".")
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "existing test")
        self.base = self.git("rev-parse", "HEAD").strip()
        self.write("go.mod", "module example.test/renamed\n\ngo 1.25.0\n")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_module_migration_still_proves_regression(self):
        self.write("go.mod", "module example.test/renamed\n\ngo 1.25.0\n")
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("proved", result.stdout)

    def test_checks_each_test_separately(self):
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        with (self.root / "value_test.go").open("a") as target:
            target.write('func TestRegressionFalseProof(t *testing.T) {}\n')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 1)
        self.assertIn("TestRegressionFalseProof passes on base", result.stderr)

    def test_checks_each_new_subtest_separately(self):
        self.regression('t.Run("existing", func(t *testing.T) {})')
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "existing regression")
        self.base = self.git("rev-parse", "HEAD").strip()
        self.regression('t.Run("existing", func(t *testing.T) {}); '
                        't.Run("real", func(t *testing.T) { '
                        'if Value() != 2 { t.Fatal("wrong value") } }); '
                        't.Run("false", func(t *testing.T) {})')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("TestRegressionValue/false passes on base", result.stderr)

    def test_rejects_unclassified_subtest_in_existing_test(self):
        self.write("value_test.go", 'package proof\nimport "testing"\n'
                   'func TestValue(t *testing.T) { t.Run("existing", func(t *testing.T) {}) }\n')
        self.git("add", ".")
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "existing test")
        self.base = self.git("rev-parse", "HEAD").strip()
        self.write("value_test.go", 'package proof\nimport "testing"\n'
                   'func TestValue(t *testing.T) { t.Run("existing", func(t *testing.T) {}); '
                   't.Run("new", func(t *testing.T) {}) }\n')
        result = self.proof()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("unclassified new test", result.stderr)

    def test_accepts_new_regression_subtest(self):
        self.regression('t.Run("existing", func(t *testing.T) {})')
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "existing regression")
        self.base = self.git("rev-parse", "HEAD").strip()
        self.regression('t.Run("existing", func(t *testing.T) {}); '
                        't.Run("new", func(t *testing.T) { '
                        'if Value() != 2 { t.Fatal("wrong value") } })')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("TestRegressionValue/new proved", result.stdout)

    def test_uses_test_fixtures(self):
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        self.write("testdata/expected", "2")
        self.write("fixture_test.go", 'package proof\nimport "os"\n'
                   'func init() { if _, err := os.ReadFile("testdata/expected"); '
                   'err != nil { panic(err) } }\n')
        self.git("add", ".")
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_existing_regression_is_not_new_proof(self):
        self.regression('if Value() != 1 { t.Fatal("wrong value") }')
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", "existing test")
        self.base = self.git("rev-parse", "HEAD").strip()
        result = self.proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("No new TestRegression", result.stdout)

    def test_rejects_failure_on_head(self):
        self.regression('t.Fatal("broken test")')
        result = self.proof()
        self.assertEqual(result.returncode, 1)
        self.assertIn("did not pass on head", result.stderr)

    def test_discovery_failure_names_the_failed_test(self):
        self.write("a/a_test.go", 'package a\nimport "testing"\n'
                   'func TestFeatureBroken(t *testing.T) { t.Fatal("broken discovery test") }\n')
        self.write("b/b_test.go", 'package b\nimport ("strings"; "testing"; "time")\n'
                   'func TestFeatureNoisy(t *testing.T) {\n'
                   '\ttime.Sleep(2 * time.Second)\n'
                   '\tfor i := 0; i < 200; i++ { t.Log(strings.Repeat("x", 100)) }\n}\n')
        self.git("add", ".")
        result = self.proof()
        self.assertEqual(result.returncode, 1)
        self.assertIn("did not pass on head during discovery", result.stderr)
        self.assertIn("FAIL example.test/proof/a TestFeatureBroken", result.stderr)
        self.assertIn("broken discovery test", result.stderr)

    def test_discovery_failure_names_the_failed_build(self):
        self.write("a/a_test.go", 'package a\nimport "testing"\n'
                   'func TestFeatureBroken(t *testing.T) { Missing() }\n')
        self.git("add", ".")
        result = self.proof()
        self.assertEqual(result.returncode, 1)
        self.assertIn("FAIL example.test/proof/a", result.stderr)
        self.assertIn("undefined: Missing", result.stderr)

    def test_failure_report_keeps_the_output_tail_without_failure_events(self):
        report = self.helper().failure_report([], "x" * 7000 + "end")
        self.assertEqual(len(report), 6000)
        self.assertTrue(report.endswith("end"))

    def commit(self, message):
        self.git("add", ".")
        self.git("-c", "user.name=Test", "-c", "user.email=test@example.test",
                 "-c", "commit.gpgsign=false", "commit", "-qm", message)

    def per_change_proof(self):
        return subprocess.run([sys.executable, str(SCRIPT), "--per-change", self.base],
                              cwd=self.root, text=True, capture_output=True,
                              env={**os.environ, "GOWORK": "off"}, timeout=90)

    def regression_then_api_change(self):
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        self.commit("fix value")
        self.regression('if Value(1) != 2 { t.Fatal("wrong value") }')
        self.write("value.go", "package proof\nfunc Value(n int) int { return n + 1 }\n")
        self.commit("change value API")

    def test_per_change_proves_regression_before_later_api_change(self):
        self.regression_then_api_change()
        result = self.per_change_proof()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("TestRegressionValue proved", result.stdout)

    def test_combined_proof_rejects_regression_after_api_change(self):
        self.regression_then_api_change()
        result = self.proof()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("not an assertion failure on base", result.stderr)

    def test_per_change_rejects_regression_passing_before_its_change(self):
        self.regression('if Value() != 1 { t.Fatal("wrong value") }')
        self.commit("false regression")
        self.write("value.go", "package proof\nfunc Value() int { return 1 }\n"
                   "func Other() int { return 2 }\n")
        self.commit("later change")
        result = self.per_change_proof()
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("TestRegressionValue passes on base", result.stderr)

    def test_per_change_rejects_regression_no_change_adds(self):
        self.regression('if Value() != 2 { t.Fatal("wrong value") }')
        self.write("value.go", "package proof\nfunc Value() int { return 2 }\n")
        module = self.helper()
        with self.assertRaisesRegex(ValueError, "no first-parent change adds and proves"):
            module.prove_changes(self.root, self.base, [(".", "TestRegressionValue")])

    def test_test_package(self):
        module = self.helper()
        self.assertEqual(module.test_package("value_test.go"), ".")
        self.assertEqual(module.test_package("internal/engine/engine_test.go"), "./internal/engine")
        self.assertEqual(module.test_package("cmd/testdata/fixture/go.mod"), "./cmd")

    def helper(self):
        spec = importlib.util.spec_from_file_location("regression_proof", SCRIPT)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module

    def test_rejects_symlink_overlay(self):
        self.write("target", "private fixture")
        (self.root / "fixture_test.go").symlink_to("target")
        self.git("add", ".")
        with tempfile.TemporaryDirectory() as temporary:
            with self.assertRaisesRegex(ValueError, "unsafe test overlay"):
                self.helper().overlay_tests(self.root, Path(temporary).resolve())

    def test_rejects_base_directory_escape(self):
        self.regression('t.Fatal("regression")')
        self.write("nested/testdata/fixture", "safe")
        self.git("add", ".")
        with tempfile.TemporaryDirectory() as temporary:
            base = Path(temporary).resolve()
            (base / "nested").symlink_to(self.root, target_is_directory=True)
            with self.assertRaisesRegex(ValueError, "unsafe base overlay"):
                self.helper().overlay_tests(self.root, base)


if __name__ == "__main__":
    unittest.main()
