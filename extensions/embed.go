// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package extensions

import "embed"

// WebExtFS embeds the ready-to-load Chrome and Firefox browser extension bundles for one-click export.
//
//go:embed webext/manifest.json webext/manifest.firefox.json webext/background.js webext/popup.html webext/popup.css webext/popup.js webext/icons/*.png
var WebExtFS embed.FS
