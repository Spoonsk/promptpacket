import unittest

from _support import REPO_ROOT

RELEASE_WORKFLOW = (REPO_ROOT / ".github" / "workflows" / "release.yml").read_text(
    encoding="utf-8"
)
CI_WORKFLOW = (REPO_ROOT / ".github" / "workflows" / "ci.yml").read_text(
    encoding="utf-8"
)


class PublishWorkflowTests(unittest.TestCase):
    def test_release_workflow_references_pypi_secret_only_as_env_value(self):
        self.assertEqual(RELEASE_WORKFLOW.count("secrets.PYPI_API_TOKEN"), 1)
        self.assertIn(
            "PYPI_API_TOKEN: ${{ secrets.PYPI_API_TOKEN }}", RELEASE_WORKFLOW
        )
        self.assertIn(
            "PYPI_TRUSTED_PUBLISHING: ${{ vars.PYPI_TRUSTED_PUBLISHING }}",
            RELEASE_WORKFLOW,
        )
        self.assertNotIn("pull_request", RELEASE_WORKFLOW)
        secret_lines = [
            line.strip()
            for line in RELEASE_WORKFLOW.splitlines()
            if "secrets." in line
        ]
        self.assertTrue(secret_lines)
        for line in secret_lines:
            self.assertRegex(
                line,
                r"^(NPM_TOKEN|PYPI_API_TOKEN): \$\{\{ secrets\.(NPM_TOKEN|PYPI_API_TOKEN) \}\}$",
                "secrets may only appear as an env value, never in run commands",
            )

    def test_publish_pypi_job_runs_after_release_with_least_privilege(self):
        self.assertRegex(RELEASE_WORKFLOW, r"(?m)^  publish-pypi:\s*$")
        pypi_start = RELEASE_WORKFLOW.index("  publish-pypi:")
        npm_start = RELEASE_WORKFLOW.index("  publish-npm:")
        release_start = RELEASE_WORKFLOW.index("  release:")
        self.assertGreater(pypi_start, npm_start)
        self.assertGreater(pypi_start, release_start)
        job = RELEASE_WORKFLOW[pypi_start:]
        self.assertIn("needs: release", job)
        self.assertIn("if: github.repository == 'Spoonsk/promptpacket'", job)
        self.assertIn("environment: pypi", job)
        self.assertIn("id-token: write", job)
        self.assertIn("contents: read", job)
        self.assertIn("actions/setup-python@v7", job)
        self.assertIn("python-version: '3.14'", job)
        self.assertIn('go run ./cmd/release-tag "$TAG"', job)
        self.assertIn("python -m unittest discover -s tests", job)
        self.assertIn("python -m pip install", job)
        self.assertIn("build twine", job)
        self.assertIn('python python/scripts/publish.py --tag "$TAG"', job)
        self.assertNotIn("twine upload", job)
        self.assertNotIn("PYPI_API_TOKEN is", job)
        self.assertNotIn("--password", job)
        self.assertNotIn("--token", job)

    def test_ci_runs_offline_pip_wrapper_tests_and_check_only_on_linux_and_windows(self):
        self.assertRegex(CI_WORKFLOW, r"(?m)^  pypi-wrapper:\s*$")
        job = CI_WORKFLOW[CI_WORKFLOW.index("  pypi-wrapper:"):]
        self.assertIn("os: [ubuntu-latest, windows-latest]", job)
        self.assertIn("actions/setup-python@v7", job)
        self.assertIn("python-version: '3.14'", job)
        self.assertIn("python -m unittest discover -s tests", job)
        self.assertIn("python -m pip install", job)
        self.assertIn("build twine", job)
        self.assertIn(
            "python scripts/publish.py --tag v0.2.0 --check-only", job
        )
        self.assertNotIn('publish.py --tag "$TAG"', job)
        self.assertNotIn("twine upload", job)
        self.assertNotIn("secrets.", CI_WORKFLOW)
        self.assertNotIn("PYPI_API_TOKEN", CI_WORKFLOW)


if __name__ == "__main__":
    unittest.main()
