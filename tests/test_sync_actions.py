import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch


ENGINE = Path(__file__).resolve().parents[1] / "scripts/sync-actions.py"
SYNC = runpy.run_path(ENGINE)["main"].__globals__
WORKFLOW = """\
name: Example
on:
  workflow_dispatch:
    inputs:
      level:
        type: choice
        options: [one, two]
        default: one
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - name: Run
        run: echo example
"""


class SyncTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        root = Path(self.temp.name)
        self.pool = root / "pool"
        self.source = self.pool / "templates"
        self.source.mkdir(parents=True)
        self.target = root / "working"
        self.target.mkdir()
        self.remote = root / "origin"
        cwd = Path.cwd()
        os.chdir(self.target)
        self.addCleanup(os.chdir, cwd)
        self.git("init", "--bare", self.remote)
        self.git("init", "-b", "trunk")
        self.git("config", "user.name", "fixture")
        self.git("config", "user.email", "fixture@example.test")
        self.git("remote", "add", "origin", self.remote)
        self.workflow = Path(".github/workflows/sample.yml")
        self.dispatcher = self.workflow.with_name("siphon-pool.yml")
        self.dispatcher.parent.mkdir(parents=True)
        self.dispatcher.write_text("consumer dispatcher")
        self.config = Path("siphon-config.yml")
        self.config.write_text("actions:\n  - sample\n")
        self.save()
        self.git("push", "origin", "HEAD:refs/heads/trunk")
        self.template = self.source / "sample.yml"
        self.template.write_text(WORKFLOW)
        self.env = {
            "ACTION_PATH": str(self.pool), "ACTIONS_LIST": "", "CONFIG_PATH": "siphon-config.yml",
            "DEFAULT_BRANCH": "trunk", "GITHUB_REF": "refs/heads/trunk",
            "GH_TOKEN": "fixture", "GITHUB_REPOSITORY": "fixture/consumer",
        }

    def git(self, *args):
        return subprocess.check_output(["git", *args], text=True, stderr=subprocess.PIPE).strip()

    def save(self):
        self.git("add", "-A")
        self.git("commit", "-m", "Fixture change")

    def sync(self, **env):
        with patch.dict(os.environ, self.env | env):
            SYNC["main"]()

    def proposals(self, requested="sample"):
        return SYNC["propose"](self.source, requested)

    def test_install_noop_and_merge_preserve_custom_defaults(self):
        self.sync()
        self.assertEqual(self.git("rev-parse", "HEAD"), self.git("ls-remote", "origin", "refs/heads/trunk").split()[0])
        self.assertEqual(self.workflow.read_text(), WORKFLOW)
        self.assertEqual(self.dispatcher.read_text(), "consumer dispatcher")
        self.assertEqual(self.proposals("all"), ({}, {}))
        self.workflow.write_text(WORKFLOW.replace("default: one", "default: 'two'").replace("echo example", "echo local"))
        self.save()
        self.git("push", "origin", "HEAD:refs/heads/trunk")
        self.template.write_text(
            WORKFLOW.replace("[one, two]", "[one, two, three]")
            .replace("default: one", "default: three\n      extra:\n        type: boolean\n        default: false")
            + "      - name: New upstream step\n        run: echo upstream\n"
        )
        self.sync()
        text = self.workflow.read_text()
        self.assertIn("default: 'two'", text)
        self.assertIn("extra:", text)
        self.assertIn("echo local", text)
        self.assertIn("echo upstream", text)
        self.assertEqual(self.proposals(), ({}, {}))

    def test_conflict_review_reused_without_pushing_or_advancing_baseline(self):
        self.sync()
        self.workflow.write_text(WORKFLOW.replace("echo example", "echo local"))
        self.save()
        self.git("push", "origin", "HEAD:refs/heads/trunk")
        previous = self.git("rev-parse", "HEAD")
        self.template.write_text(WORKFLOW.replace("echo example", "echo upstream"))
        real_output = subprocess.check_output
        real_run = subprocess.run
        calls = []

        def output(args, **kwargs):
            if args[:3] == ["gh", "pr", "list"]:
                return json.dumps([{"url": "existing review"}] if calls else [])
            return real_output(args, **kwargs)

        def run(args, **kwargs):
            if args[:3] == ["gh", "pr", "create"]:
                calls.append(args)
                return subprocess.CompletedProcess(args, 0)
            return real_run(args, **kwargs)

        with patch.object(subprocess, "check_output", side_effect=output), patch.object(subprocess, "run", side_effect=run):
            self.sync()
            self.git("reset", "--hard", previous)
            self.sync()
        self.assertEqual(len(calls), 1)
        self.assertNotIn("--draft", calls[0])
        review = self.git("ls-remote", "origin", "refs/heads/siphon/review-*").split()[0]
        report = json.loads(self.git("show", f"{review}:.github/siphon/review/sample.json"))
        self.assertIn("echo local", report["candidate"][str(self.workflow)]["text"])
        self.assertIn("echo upstream", report["next_baseline"]["files"][str(self.workflow)]["text"])
        self.assertEqual(self.git("ls-remote", "origin", "refs/heads/trunk").split()[0], previous)

    def test_removal_and_incompatible_default_keep_customized_files(self):
        self.sync()
        self.workflow.write_text(WORKFLOW.replace("default: one", "default: two"))
        self.template.write_text(WORKFLOW.replace("[one, two]", "[one]"))
        changes, reviews = self.proposals()
        self.assertFalse(changes)
        self.assertIn("no longer compatible", next(iter(reviews.values()))["text"])
        self.assertTrue(self.proposals("none")[1])
        self.workflow.write_text(WORKFLOW)
        self.template.unlink()
        changes, reviews = self.proposals()
        self.assertIn(self.workflow, changes)
        self.assertIsNone(changes[self.workflow])
        self.assertIsNone(changes[Path(".github/siphon/baselines/sample.json")])
        self.assertFalse(reviews)

    def test_preexisting_companion_and_untrusted_selection(self):
        (self.source / "claude-replies.yml").write_text(WORKFLOW)
        (self.source / "scripts").mkdir()
        (self.source / "scripts/review-replies.sh").write_text("#!/usr/bin/env bash\nprintf 'safe\\n'\n")
        companion = Path(".github/scripts/review-replies.sh")
        self.sync(ACTIONS_LIST="sample, claude-replies")
        self.assertTrue(companion.stat().st_mode & 0o111)
        (self.source / "scripts/review-replies.sh").unlink()
        self.assertIsNone(self.proposals("sample claude-replies")[0][companion])
        (self.source / "claude-replies.yml").write_text(WORKFLOW.replace("echo example", f"bash {companion}"))
        changes, reviews = self.proposals("sample claude-replies")
        self.assertFalse(changes)
        self.assertIn("still references", next(iter(reviews.values()))["text"])
        with self.assertRaisesRegex(ValueError, "Invalid actions selection"):
            self.proposals("sample, ../other")
        with self.assertRaisesRegex(ValueError, "default branch"):
            self.sync(GITHUB_REF="refs/heads/topic")
        legacy = self.workflow.with_name("legacy.yml")
        legacy.write_text(WORKFLOW.replace("Example", "Local"))
        (self.source / "legacy.yml").write_text(WORKFLOW)
        self.assertIn(Path(".github/siphon/review/legacy.json"), self.proposals("all")[1])

    def test_config_file_loading_and_validation(self):
        self.assertEqual(SYNC["load_config"]("siphon-config.yml"), "sample")
        self.config.write_text("actions: all\n")
        self.assertEqual(SYNC["load_config"]("siphon-config.yml"), "all")
        self.config.write_text("other: []\n")
        with self.assertRaisesRegex(ValueError, "must be a YAML mapping with an 'actions' key"):
            SYNC["load_config"]("siphon-config.yml")
        self.config.unlink()
        with self.assertRaisesRegex(ValueError, "Copy config/siphon-config.yml"):
            SYNC["load_config"]("siphon-config.yml")

    def test_protected_branch_falls_back_to_review(self):
        git = SYNC["git"]
        with (
            patch.dict(SYNC, git=lambda *args, **kwargs: (
                subprocess.CompletedProcess(args, 1, "", "remote: GH013")
                if args == ("push", "origin", "HEAD:refs/heads/trunk") else git(*args, **kwargs)
            )),
            patch.dict(SYNC, review_pr=lambda *args: self.assertIn(self.workflow, args[1])),
        ):
            self.sync()
        self.assertNotEqual(self.git("rev-parse", "HEAD"), self.git("ls-remote", "origin", "refs/heads/trunk").split()[0])


if __name__ == "__main__":
    unittest.main()
