"use strict";

const { defineConfig } = require("@vscode/test-cli");

const common = {
	files: "test/integration/**/*.test.js",
	workspaceFolder: "test/fixtures/editors.code-workspace",
	extensionDevelopmentPath: ".",
	mocha: {
		ui: "tdd",
		timeout: 30000,
	},
	launchArgs: [
		"--disable-extensions",
		"--disable-telemetry",
		"--skip-release-notes",
		"--skip-welcome",
	],
};

module.exports = defineConfig([
	{ ...common, label: "stable", version: "stable" },
	{ ...common, label: "insiders", version: "insiders" },
	{
		...common,
		label: "go-debug",
		version: "stable",
		files: "test/debug/go-debug.test.js",
		workspaceFolder: "test/fixtures/go-debug",
	},
]);
