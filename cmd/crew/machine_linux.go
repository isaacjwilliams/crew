package main

import "syscall"

// machineName is this machine's name in the lease when CREW_HOST isn't set: its
// short hostname.
func machineName() string { return shortHostname() }

// installTools is how crew install suggests installing the tools it's missing.
const installTools = "on CachyOS: sudo pacman -S --needed git github-cli curl"

// ioctlGetTermios is the ioctl that reads a terminal's settings, for isTerminal.
const ioctlGetTermios = syscall.TCGETS

// endWithParent has the system send TERM to a process started with attr once this one has
// gone, however it ends. Linux sends it when the thread that started the process ends
// (prctl(2), PR_SET_PDEATHSIG). Go ends a thread early only when a goroutine locked to it
// returns, and crew locks none.
func endWithParent(attr *syscall.SysProcAttr) { attr.Pdeathsig = syscall.SIGTERM }
