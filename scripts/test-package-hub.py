"""Check candidate metadata decisions without a Docker daemon or Git checkout."""

import json
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest.mock import patch

module = runpy.run_path(str(Path(__file__).with_name("package-hub.py")))
verify = module["verify"]
commit = "a" * 40
iid = "sha256:" + "b" * 64


class CandidateTests(unittest.TestCase):
    def setUp(self):
        self.hub = dict(project="PierOps", stage="acceptance", source_commit=commit,
                        image_id=iid, os="linux", arch="amd64", frontend="legacy", notifications=False, user="pierops")
        self.agent = dict(project="PierOps", stage="acceptance", source_commit=commit,
                          os="linux", arch="arm64")
        self.image = dict(Id=iid, Os="linux", Architecture="amd64",
                          Config=dict(User="pierops", Labels={module["REVISION"]: commit,
                                                            module["FRONTEND"]: "legacy",
                                                            module["NOTIFICATIONS"]: "false"}))

    @patch("subprocess.run")
    @patch("subprocess.check_output")
    def test_build_uses_only_archived_sources(self, docker, run):
        build = module["build"]
        docker.side_effect = [iid.encode(), json.dumps([self.image])]
        with tempfile.TemporaryDirectory() as tmp, patch.dict(build.__globals__, ROOT=Path(tmp)):
            build(commit, "false")
            clean, archive, image = run.call_args_list
            self.assertEqual(clean.args[0][:4], ["git", "diff", "--quiet", commit])
            self.assertEqual(archive.args[0], ["git", "archive", "--format=tar", commit, *module["INPUTS"]])
            self.assertIs(archive.kwargs["stdout"], image.kwargs["stdin"])
            self.assertEqual(image.args[0][-3:], ["-f", "Dockerfile.hub", "-"])
            self.assertIn("web/clarity", archive.args[0])
            self.assertIn("PIEROPS_FRONTEND=legacy", image.args[0])
            self.assertIn("PIEROPS_NOTIFICATIONS=false", image.args[0])
            self.assertIn("PIEROPS_REVISION=" + commit, image.args[0])
            self.assertIn(module["REVISION"] + "=" + commit, image.args[0])
            manifest, = Path(tmp).glob("bin/releases/pilot-*/BUILD.json")
            self.assertEqual(json.loads(manifest.read_bytes()), self.hub)

    @patch("subprocess.run")
    @patch("subprocess.check_output")
    def test_clarity_requires_matching_inputs_label_and_manifest(self, docker, run):
        build = module["build"]
        self.image["Config"]["Labels"][module["FRONTEND"]] = "clarity"
        docker.side_effect = [iid.encode(), json.dumps([self.image])]
        with tempfile.TemporaryDirectory() as tmp, patch.dict(build.__globals__, ROOT=Path(tmp)):
            build(commit, "false", "clarity")
            command = run.call_args_list[-1].args[0]
            self.assertIn("PIEROPS_REVISION=" + commit, command)
            self.assertIn("PIEROPS_FRONTEND=clarity", command)
            self.assertIn(module["FRONTEND"] + "=clarity", command)
            path, = Path(tmp).glob("bin/releases/pilot-*/BUILD.json")
            manifest = json.loads(path.read_bytes())
        docker.side_effect = None
        docker.return_value = json.dumps([self.image])
        verify(manifest, commit, "false", self.agent, "clarity")
        with self.assertRaises(ValueError):
            verify(manifest, commit, "false", self.agent, "legacy")
        with self.assertRaises(ValueError):
            verify(self.hub, commit, "false", self.agent, "clarity")
        with self.assertRaises(ValueError):
            build(commit, "false", "unknown")
        del self.image["Config"]["Labels"][module["FRONTEND"]]
        docker.return_value = json.dumps([self.image])
        with self.assertRaises(ValueError):
            verify(manifest, commit, "false", self.agent, "clarity")

    @patch("subprocess.check_output")
    def test_cross_arch_agent_and_wrong_revision(self, docker):
        docker.return_value = json.dumps([self.image])
        verify(self.hub, commit, "false", self.agent)
        with self.assertRaises(ValueError):
            verify(self.hub, commit, "false", dict(self.agent, source_commit="c" * 40))
        with self.assertRaises(ValueError):
            verify(self.hub, commit, "true", None)
        with self.assertRaises(ValueError):
            verify(self.hub, "d" * 40, "false", None)
        with self.assertRaises(ValueError):
            verify(dict(self.hub, arch="arm64"), commit, "false", None)

    @patch("subprocess.check_output")
    def test_reject_tags_and_unexpected_image(self, docker):
        with self.assertRaises(ValueError):
            verify(dict(self.hub, image_id="pierops-hub:dev"), commit, "false", None)
        docker.assert_not_called()
        for change in (dict(Id="sha256:" + "c" * 64), dict(Os="windows"),
                       dict(Config=dict(self.image["Config"], User="root")),
                       dict(Config=dict(self.image["Config"], Labels={}))):
            with self.subTest(change=change), self.assertRaises(ValueError):
                docker.return_value = json.dumps([dict(self.image, **change)])
                verify(self.hub, commit, "false", None)


if __name__ == "__main__":
    unittest.main()
