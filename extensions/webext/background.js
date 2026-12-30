// WebExtension Native Messaging bridge connecting browser events to io.github.scriptk1d.siphon.
const NATIVE_HOST_ID = "io.github.scriptk1d.siphon";

chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.create({
    id: "siphon-download-link",
    title: "Download with Siphon",
    contexts: ["link", "media"]
  });
  chrome.contextMenus.create({
    id: "siphon-mirror-site",
    title: "Mirror Current Site Offline with Siphon",
    contexts: ["page"]
  });
});
