// Package canary holds the env-driven live forge canary script
// (canary/canary.py, Python 3 standard library only) and its Go test suite.
//
// The tests invoke the script against local mock GitHub/Azure DevOps HTTP
// servers and real local bare git repositories (never the network). The live
// canary itself runs only from the scheduled/manual canary workflow, is not a
// required PR check, and skips cleanly when its secrets/variables are absent.
package canary
