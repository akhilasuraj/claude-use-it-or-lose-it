//go:build !windows

package main

// Only Windows gets the firewall check and button. macOS asks with its own dialog when its
// firewall is on, and desktop Linux usually has no inbound firewall; the README covers both.

func checkFirewall(string) (fwReport, error) { return fwReport{}, errFirewallUnsupported }

func allowFirewall(int) error { return errFirewallUnsupported }
