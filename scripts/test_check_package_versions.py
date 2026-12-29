"""Tests for release-version consistency checks."""
import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("check-package-versions.py")
spec = importlib.util.spec_from_file_location("check_package_versions", SCRIPT)
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)


class CheckPackageVersionsTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.write("gen/python/pyproject.toml", '[project]\nname = "haikeilabs-connector-contracts"\nversion = "0.25.0"\n')
        self.write("gen/python/uv.lock", 'version = 1\n[[package]]\nname = "haikeilabs-connector-contracts"\nversion = "0.25.0"\n')
        self.write("gen/ts/package.json", json.dumps({"version": "0.25.0"}))
        self.write("gen/ts/package-lock.json", json.dumps({"version": "0.25.0", "packages": {"": {"version": "0.25.0"}}}))
        self.write("gen/rust/Cargo.toml", '[package]\nname = "haikeilabs-connector-contracts"\nversion = "0.25.0"\n')
        self.write("gen/rust/Cargo.lock", 'version = 4\n[[package]]\nname = "haikeilabs-connector-contracts"\nversion = "0.25.0"\n')
        self.write("scripts/parity/rust/Cargo.lock", 'version = 4\n[[package]]\nname = "haikeilabs-connector-contracts"\nversion = "0.25.0"\n')
        self.write("manifest/connector-manifest.v1.json", json.dumps({"contracts_version": "v0.25.0"}))
        self.write("buf.gen.yaml", "      - contracts_version=v0.25.0\n")

    def tearDown(self):
        self.temp.cleanup()

    def write(self, relative, contents):
        path = self.root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(contents, encoding="utf-8")
        return path

    def test_matching_package_and_release_versions_pass(self):
        self.assertEqual(checker.check_versions(self.root), "0.25.0")

    def test_stale_manifest_version_fails(self):
        self.write("manifest/connector-manifest.v1.json", '{"contracts_version":"v0.24.0"}')
        with self.assertRaisesRegex(ValueError, "Connector manifest"):
            checker.check_versions(self.root)

    def test_stale_python_lock_version_fails(self):
        self.write("gen/python/uv.lock", '[[package]]\nname = "haikeilabs-connector-contracts"\nversion = "0.24.0"\n')
        with self.assertRaisesRegex(ValueError, "Python lockfile"):
            checker.check_versions(self.root)

    def test_stale_typescript_lock_header_fails(self):
        self.write("gen/ts/package-lock.json", json.dumps({"version": "0.24.0", "packages": {"": {"version": "0.25.0"}}}))
        with self.assertRaisesRegex(ValueError, "TypeScript lockfile header"):
            checker.check_versions(self.root)

    def test_stale_typescript_lock_package_fails(self):
        self.write("gen/ts/package-lock.json", json.dumps({"version": "0.25.0", "packages": {"": {"version": "0.24.0"}}}))
        with self.assertRaisesRegex(ValueError, "TypeScript lockfile"):
            checker.check_versions(self.root)

    def test_stale_rust_package_lock_fails(self):
        self.write("gen/rust/Cargo.lock", 'version = 4\n[[package]]\nname = "haikeilabs-connector-contracts"\nversion = "0.24.0"\n')
        with self.assertRaisesRegex(ValueError, "Rust lockfile"):
            checker.check_versions(self.root)

    def test_stale_rust_parity_lock_fails(self):
        self.write("scripts/parity/rust/Cargo.lock", 'version = 4\n[[package]]\nname = "haikeilabs-connector-contracts"\nversion = "0.24.0"\n')
        with self.assertRaisesRegex(ValueError, "Rust parity lockfile"):
            checker.check_versions(self.root)

    def test_stale_buf_version_fails(self):
        self.write("buf.gen.yaml", "      - contracts_version=v0.24.0\n")
        with self.assertRaisesRegex(ValueError, "buf.gen.yaml"):
            checker.check_versions(self.root)


if __name__ == "__main__":
    unittest.main()
