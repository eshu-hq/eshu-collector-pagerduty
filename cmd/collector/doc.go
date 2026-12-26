// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command collector is the Eshu PagerDuty collector component.
//
// With no arguments (or --sdk-stdio) it reads one collector-sdk/v1alpha1
// Request from standard input, runs the claim, and writes one Result to
// standard output. With the seed subcommand it copies itself and its manifest
// into a directory so an init container can hand them to the component home.
package main
