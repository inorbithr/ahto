// Package workspace moves the files of a run between the user's machine and the peer
// that runs the agent (atlas/rfc/0023).
//
// In: Bundle writes a Git bundle of one commit and its history. It never reads the
// working folder, so untracked files, .env files and other local secrets do not leave
// the machine. Unpack checks the bundle and checks the commit out, detached, in an
// empty folder on the peer.
//
// Out: Patch is everything the run changed in that folder against the commit, as a
// binary-safe Git patch. Apply puts it on the user's repository, only when HEAD is
// still that commit and the tracked files are clean, and only after the result was
// built in a throwaway index and checked: no path outside the repository, no .git
// path, no submodule and no symbolic link that leads out. The patch is untrusted input.
//
// Every git command runs through a git.Runner, with its environment and config.
package workspace
