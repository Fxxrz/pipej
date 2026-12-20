"""Exercise the direct installer with real release archives in disposable prefixes."""

import argparse
import gzip
import hashlib
import io
from pathlib import Path
import platform
import subprocess
import tarfile
import tempfile
import unittest


INSTALLER = Path(__file__).resolve().parents[1] / "install.sh"


class DirectInstallerTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="pipej-installer-test-", dir="/private/tmp")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.prefix = self.root / "install with spaces"
        self.home = self.root / "home"
        self.home.mkdir()
        self.command = self.prefix / "bin/pipej"
        self.state = self.home / "Library/Application Support/pipej/profile.json"
        self.state.parent.mkdir(parents=True)
        self.state.write_text("test settings\n")
        self.env = {"HOME": str(self.home), "PATH": "/usr/bin:/bin", "LC_ALL": "C"}

    def invoke(self, *args, error=None):
        result = subprocess.run(
            ["/bin/bash", str(INSTALLER), *map(str, args), "--prefix", str(self.prefix)],
            env=self.env, capture_output=True, text=True, timeout=30,
        )
        if error is None:
            self.assertEqual(result.returncode, 0, result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(error, result.stderr)
        self.assertEqual(self.state.read_text(), "test settings\n")
        return result

    def install(self, version=None, archive=None, sha=None, error=None):
        version = version or self.current
        archive = archive or self.archives[version]
        if sha is None:
            with archive.open("rb") as file:
                sha = hashlib.file_digest(file, "sha256").hexdigest()
        return self.invoke("install", "--version", version, "--archive", archive, "--sha256", sha, error=error)

    def installed_version(self):
        return subprocess.check_output([self.command, "version"], env=self.env, text=True, timeout=8).strip()

    def modified(self, member=None, excluded=None, duplicate=False):
        result = self.root / "modified.tar.gz"
        with tarfile.open(self.archives[self.current], "r:gz") as source, tarfile.open(result, "w:gz") as output:
            for info in source:
                if info.name != excluded:
                    content = source.extractfile(info)
                    output.addfile(info, content)
                    if duplicate and info.name == "VERSION":
                        content.seek(0)
                        output.addfile(info, content)
            if member is not None:
                output.addfile(member, io.BytesIO(b"x" * member.size))
        return result

    def test_install_upgrade_rollback_and_uninstall(self):
        self.install(self.previous)
        self.assertEqual(self.installed_version(), self.previous)
        self.install()
        self.assertEqual(self.installed_version(), self.current)
        self.install()
        self.install(self.previous, error="explicit rollback")
        self.assertEqual(self.installed_version(), self.current)
        self.invoke("rollback", "--version", self.previous)
        self.assertEqual(self.installed_version(), self.previous)
        self.install()
        self.assertEqual(self.installed_version(), self.current)
        other = self.prefix / "bin/other-tool"
        other.write_text("foreign\n")
        self.invoke("uninstall")
        self.assertFalse(self.command.is_symlink())
        self.assertFalse((self.prefix / "share/pipej").exists())
        self.assertEqual(other.read_text(), "foreign\n")

    def test_licensed_package_retains_its_product_license(self):
        self.install(archive=self.modified(excluded="LICENSE"), error="archive entries")
        self.install()
        installed = self.prefix / f"share/pipej/releases/{self.current}/LICENSE"
        self.assertEqual(installed.read_bytes(), (INSTALLER.parent / "LICENSE").read_bytes())

    def test_wrong_hash_and_wrong_version_preserve_active_release(self):
        self.install(self.previous)
        self.install(sha="0" * 64, error="SHA-256")
        self.install("42.0.0", archive=self.archives[self.current], error="package version")
        self.assertEqual(self.installed_version(), self.previous)

    def test_unmanaged_command_is_not_overwritten(self):
        self.command.parent.mkdir(parents=True)
        self.command.write_text("not yours\n")
        self.install(error="Refusing to adopt")
        self.assertEqual(self.command.read_text(), "not yours\n")

    def test_tampered_retained_files_fail_closed(self):
        self.install(self.previous)
        self.install()
        notice = self.prefix / f"share/pipej/releases/{self.previous}/NOTICE-Paho"
        notice.write_text("changed\n")
        self.invoke("rollback", "--version", self.previous, error="retained release has changed")
        self.invoke("uninstall", error="retained release has changed")
        self.assertEqual(self.installed_version(), self.current)
        self.assertEqual(notice.read_text(), "changed\n")

    def test_install_lock_blocks_a_second_process(self):
        self.install(self.previous)
        lock = self.prefix / "share/pipej/.install.lock"
        lock.mkdir()
        self.install(error="Another installer is active")
        self.assertTrue(lock.is_dir())
        self.assertEqual(self.installed_version(), self.previous)

    def test_symlink_and_world_writable_prefixes_are_refused(self):
        real = self.root / "outside"
        real.mkdir()
        self.prefix.symlink_to(real, target_is_directory=True)
        self.install(error="is a link")
        self.assertEqual(list(real.iterdir()), [])
        self.prefix.unlink()
        self.prefix.mkdir()
        self.prefix.chmod(0o777)
        self.install(error="Unsafe directory")
        self.assertEqual(list(self.prefix.iterdir()), [])

    def test_acl_grant_is_refused(self):
        self.prefix.mkdir()
        subprocess.run(["/bin/chmod", "+a", "everyone allow add_file,delete_child", self.prefix], check=True)
        self.install(error="filesystem ACL")
        self.assertEqual(list(self.prefix.iterdir()), [])

    def test_private_scratch_rejects_inherited_acl_grants(self):
        installer = INSTALLER.read_text()
        start = installer.index("safe_acl() {")
        end = installer.index("prepare_path() {", start)
        policy = installer.split("require_supported_macos() {", 1)[0] + installer[start:end]
        policy += '\nowner_uid=$(id -u)\nsafe_dir "$1" private\n'
        parent = self.root / "scratch-parent"
        parent.mkdir(mode=0o700)
        safe = parent / "safe"
        safe.mkdir(mode=0o700)
        command = ["/bin/bash", "-c", policy, "scratch-policy"]
        subprocess.run([*command, safe], env=self.env, check=True, timeout=5)
        subprocess.run(["/bin/chmod", "+a", "everyone allow list,search,directory_inherit", parent], check=True)
        inherited = parent / "inherited"
        inherited.mkdir(mode=0o700)
        result = subprocess.run([*command, inherited], env=self.env, capture_output=True, text=True, timeout=5)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("filesystem ACL", result.stderr)

    def test_macos_minimum_matches_formula(self):
        policy = INSTALLER.read_text().split("usage() {", 1)[0] + 'require_supported_macos "$1"\n'
        command = ["/bin/bash", "-c", policy, "version-policy"]
        for version in ("13.0", "26.1.1"):
            subprocess.run([*command, version], check=True, env=self.env, timeout=5)
        result = subprocess.run([*command, "12.7.6"], env=self.env, capture_output=True, text=True, timeout=5)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("macOS 13", result.stderr)
        renderer = INSTALLER.parent / "scripts/render-homebrew.sh"
        common = [self.archives[self.current].parent, "https://example.invalid/pipej", "https://example.invalid/assets"]
        formula = subprocess.check_output(["/bin/bash", renderer, self.current, *common], text=True, timeout=10)
        self.assertIn("depends_on macos: :ventura", formula)
        self.assertIn('license "MIT"', formula)
        self.assertIn('pkgshare.install "LICENSE",', formula)
        old = subprocess.run(["/bin/bash", renderer, "0.1.0-dev.9", *common], capture_output=True, text=True, timeout=10)
        self.assertNotEqual(old.returncode, 0)
        self.assertEqual(old.stdout, "")
        self.assertIn("direct installer for older previews", old.stderr)

    def test_wrong_architecture_is_refused_before_activation(self):
        self.install(archive=self.other_arch, error="native Mac architecture")
        self.assertFalse(self.command.exists())

    def test_link_entries_are_refused_even_with_a_pinned_hash(self):
        for kind in (tarfile.SYMTYPE, tarfile.LNKTYPE):
            with self.subTest(kind=kind):
                entry = tarfile.TarInfo("pipej")
                entry.type = kind
                entry.linkname = "/bin/echo"
                archive = self.modified(member=entry, excluded="pipej")
                self.install(archive=archive, error="non-regular")
                self.assertFalse(self.command.exists())

    def test_traversal_duplicate_and_incomplete_archives_are_refused(self):
        entry = tarfile.TarInfo("../outside")
        entry.size = 1
        for changes in ({"member": entry}, {"duplicate": True}, {"excluded": "NOTICE-Paho"}):
            with self.subTest(changes=changes):
                self.install(archive=self.modified(**changes), error="archive entries")
                self.assertFalse((self.root / "outside").exists())
                self.assertFalse(self.command.exists())

    def test_uncompressed_size_is_bounded(self):
        oversized = self.root / "large.tar.gz"
        with gzip.open(oversized, "wb") as file:
            block = b"\0" * (1024 * 1024)
            for _ in range(33):
                file.write(block)
        self.install(archive=oversized, error="oversize")
        self.assertFalse(self.command.exists())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("current_directory", type=Path)
    parser.add_argument("previous_directory", type=Path)
    args = parser.parse_args()
    arch = {"arm64": "arm64", "x86_64": "amd64"}[platform.machine()]
    other = {"arm64": "amd64", "amd64": "arm64"}[arch]

    def asset(directory, platform_arch):
        path, = directory.glob(f"pipej-*-darwin-{platform_arch}.tar.gz")
        return path.resolve(strict=True)

    current = asset(args.current_directory, arch)
    previous = asset(args.previous_directory, arch)
    case = DirectInstallerTest
    case.current = current.name.removeprefix("pipej-").removesuffix(f"-darwin-{arch}.tar.gz")
    case.previous = previous.name.removeprefix("pipej-").removesuffix(f"-darwin-{arch}.tar.gz")
    case.archives = {case.current: current, case.previous: previous}
    case.other_arch = asset(args.current_directory, other)
    unittest.main(argv=[__file__], verbosity=2)


if __name__ == "__main__":
    main()
