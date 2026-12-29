#!/usr/bin/env python3
"""Check release versions across generated packages and release metadata."""
import json
import re
import sys
import tomllib
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load_json(root: Path, path: str) -> dict:
    return json.loads((root / path).read_text(encoding="utf-8"))


def load_toml(root: Path, path: str) -> dict:
    return tomllib.loads((root / path).read_text(encoding="utf-8"))


def check_versions(root: Path = ROOT) -> str:
    python_package = load_toml(root, "gen/python/pyproject.toml")["project"]["version"]
    ts_package = load_json(root, "gen/ts/package.json")["version"]
    rust_package = load_toml(root, "gen/rust/Cargo.toml")["package"]["version"]
    expected = python_package
    versions = {
        "Python package": python_package,
        "TypeScript package": ts_package,
        "Rust package": rust_package,
        "Python lockfile": next(
            p["version"] for p in load_toml(root, "gen/python/uv.lock")["package"]
            if p["name"] == "haikeilabs-connector-contracts"
        ),
        "TypeScript lockfile": load_json(root, "gen/ts/package-lock.json")["packages"][""]["version"],
        "TypeScript lockfile header": load_json(root, "gen/ts/package-lock.json")["version"],
        "Rust lockfile": next(
            p["version"] for p in load_toml(root, "gen/rust/Cargo.lock")["package"]
            if p["name"] == "haikeilabs-connector-contracts"
        ),
        "Rust parity lockfile": next(
            p["version"] for p in load_toml(root, "scripts/parity/rust/Cargo.lock")["package"]
            if p["name"] == "haikeilabs-connector-contracts"
        ),
        "Connector manifest": load_json(root, "manifest/connector-manifest.v1.json")["contracts_version"],
    }
    wanted = {name: (f"v{expected}" if name == "Connector manifest" else expected) for name in versions}
    for name, actual in versions.items():
        if actual != wanted[name]:
            raise ValueError(f"{name} version {actual!r} does not match {wanted[name]!r}")

    buf_text = (root / "buf.gen.yaml").read_text(encoding="utf-8")
    buf_versions = re.findall(r"^\s*- contracts_version=(v[^\s]+)\s*$", buf_text, re.MULTILINE)
    if buf_versions != [f"v{expected}"]:
        raise ValueError(f"buf.gen.yaml contracts_version values {buf_versions!r} do not match v{expected!r}")
    return expected


if __name__ == "__main__":
    try:
        version = check_versions()
    except (ValueError, KeyError, OSError, StopIteration) as error:
        print(error, file=sys.stderr)
        sys.exit(1)
    print(f"Release versions agree: {version}")
