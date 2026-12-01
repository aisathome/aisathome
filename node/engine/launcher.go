// SPDX-License-Identifier: Apache-2.0
package engine

// LauncherCommand is the agent's hidden command that starts a sandboxed engine (Linux):
// `<agent> engine-exec -- <program> [<args>]`, with the Sandbox as JSON on file descriptor 3 and a
// status pipe on 4. It confines its own process (no_new_privs, Landlock, the truncate guard; and the
// engine's own threads' files in /proc, which only the engine's process can name: ownThreads) and
// then executes the program in place, so the engine keeps its pid, process group and parent-death
// signal. The agent itself is never confined. A program with an agent in it calls RunLauncher
// first thing in main when its first argument is LauncherCommand; the agent's own executable
// (os.Executable) is the launcher.
const LauncherCommand = "engine-exec"
