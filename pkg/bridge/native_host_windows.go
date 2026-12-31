// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

//go:build windows

package bridge

import "os/exec"

func registerWindowsNativeHostRegistry(chromeManifestPath, firefoxManifestPath string) {
	if chromeManifestPath != "" {
		for _, key := range []string{
			`HKCU\Software\Google\Chrome\NativeMessagingHosts\` + NativeHostName,
			`HKCU\Software\Microsoft\Edge\NativeMessagingHosts\` + NativeHostName,
			`HKCU\Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + NativeHostName,
		} {
			_ = exec.Command("reg.exe", "add", key, "/ve", "/t", "REG_SZ", "/d", chromeManifestPath, "/f").Run()
		}
	}
	if firefoxManifestPath != "" {
		key := `HKCU\Software\Mozilla\NativeMessagingHosts\` + NativeHostName
		_ = exec.Command("reg.exe", "add", key, "/ve", "/t", "REG_SZ", "/d", firefoxManifestPath, "/f").Run()
	}
}
