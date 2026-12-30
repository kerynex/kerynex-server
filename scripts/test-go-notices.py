"""Exercise offline packaging failures without loading any installed modules."""

import base64
import hashlib
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import patch
import zipfile

API = runpy.run_path(str(Path(__file__).with_name("go-notices.py")))


class NoticesTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.cache = Path(tmp.name)
        self.archive = self.cache / "cache/download/example.org/!lib/@v/v1.0.0.zip"
        self.archive.parent.mkdir(parents=True)

    def write(self, files):
        lines = []
        with zipfile.ZipFile(self.archive, "w") as archive:
            for path, data in files.items():
                name = "example.org/Lib@v1.0.0/" + path
                archive.writestr(name, data)
                lines.append((name, hashlib.sha256(data).hexdigest()))
        record = "".join(f"{digest}  {name}\n" for name, digest in sorted(lines))
        return "h1:" + base64.b64encode(hashlib.sha256(record.encode()).digest()).decode()

    def load(self, checksum):
        return API["module_texts"](self.cache, "example.org/Lib", "v1.0.0", checksum)

    def test_nested_notices_and_escaped_module_name(self):
        files = {"NOTICE": b"notice", "LICENSE.md": b"license", "sub/COPYING": b"copy"}
        checksum = self.write({**files, "package.go": b"package example"})
        self.assertEqual(files, self.load(checksum))

    def test_missing_top_level_text(self):
        checksum = self.write({"sub/LICENSE": b"nested"})
        with self.assertRaisesRegex(ValueError, "top-level"):
            self.load(checksum)

    def test_code_change_invalidates_unchanged_license(self):
        checksum = self.write({"LICENSE": b"unchanged", "package.go": b"package old"})
        self.write({"LICENSE": b"unchanged", "package.go": b"package new"})
        with self.assertRaisesRegex(ValueError, "checksum"):
            self.load(checksum)

    def test_parent_traversal(self):
        checksum = self.write({"LICENSE": b"root", "../NOTICE": b"outside"})
        with self.assertRaisesRegex(ValueError, "Invalid path"):
            self.load(checksum)

    def test_no_local_replacements_or_unrelated_executables(self):
        deps = API["dependencies"]
        prefix = "server: go1.26.2\n\tpath\t" + API["SERVER"] + "/cmd/server\n"
        with patch.dict(deps.__globals__, go=lambda *_: prefix + "\t=>\tlocal"):
            for binary, version, why in (("admin", "go1.26.2", "command"),
                                         ("server", "go1.27.0", "version"),
                                         ("server", "go1.26.2", "Replace")):
                with self.subTest(binary=binary, version=version):
                    with self.assertRaisesRegex(ValueError, why):
                        list(deps(Path(binary), version))


if __name__ == "__main__":
    unittest.main()
