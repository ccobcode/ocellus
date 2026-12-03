import assert from "node:assert/strict";
import { test } from "node:test";
import { BookOpen, Command } from "lucide-react";
import { commandIcon } from "./command-icons.ts";

test("all built-in commands share one command-type icon", () => {
    for (const name of ["compact", "loop", "bug"]) {
        assert.equal(commandIcon(name), Command, name);
    }
});

test("skill commands use the same book icon as Skills, including namespaced names", () => {
    for (const name of ["review", "team:review", "team/review", "constructor", "toString"]) {
        assert.equal(commandIcon(name), BookOpen, name);
    }
});
