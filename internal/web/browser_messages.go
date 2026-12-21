package web

import "encoding/json"

// Browser sources share the main catalog; public pages need only browser copy.
var browserSources = []string{
	"Enter a positive storage limit in GiB, or leave it blank.",
	"Shared connections require a bucket.",
	"Access expires {date}.",
	"Cancel",
	"Cast SDK could not load. Check browser support and network access.",
	"Cast disconnected. Reconnect, then explicitly resume or start casting again.",
	"Cast disconnected. Start casting again to continue.",
	"Cast is disconnecting. Wait a moment, then choose a device again.",
	"Cast is unavailable. Use HTTPS in supported Chrome on the receiver's network.",
	"Cast to the connected receiver or choose a device",
	"Casting stopped.",
	"Casting {name}.",
	"Choose a Cast device…",
	"Connection could not be saved. Your entries are still here; check your connection and retry.",
	"Could not load folders. Collapse and expand this folder to retry.",
	"Device selection canceled.",
	"Directory path: {path}",
	"Disconnecting the Cast session…",
	"File action",
	"Loading folders…",
	"Move file",
	"No subfolders",
	"Other users mapping this location access the same objects.",
	"Pause",
	"Play",
	"Playback access expired, was revoked, or the source disappeared. Start again to continue.",
	"Playback access expired. Start casting again to continue.",
	"Preparing playback…",
	"Reconnect to the same Cast session or start a new cast.",
	"Rename file",
	"Requires HTTPS, supported Chrome, and a reachable Cast device",
	"Resume",
	"Slideshow finished. Choose Previous or enable Loop to continue.",
	"Slideshow paused while the page is hidden. Return and select Resume; keep this page active.",
	"Slideshow paused. Keep this page active for timed advancement.",
	"Slideshow playing.",
	"Stopped. Temporary share cleanup failed; revoke it in Sharing or let it expire.",
	"Storage path: {path}",
	"The file will keep its name.",
	"The request could not be completed. Your entries are still here; check your connection and retry.",
	"This file is already in this folder.",
	"This folder has no JPEG or PNG pictures.",
	"This folder has no pictures, or the selected path is invalid.",
	"The Cast device could not load {name}. Check its connection and format support.",
	"{name} is too large to cast. Try a smaller copy.",
	"Files could not read {name}. Check the file format or try a new copy.",
	"Could not prepare {name} for casting. Check the connection and try again.",
	"Unable to connect to the Cast device. Check its availability and try again.",
	"Unable to connect to the Cast device. Try again.",
	"Unable to prepare playback. Check access, file format, and storage availability.",
	"Unable to start casting. Check the source and device, then retry.",
	"Video ended or was stopped on the receiver.",
	"{name} · {position} of {total}",
	"{name} · {position} of {total} · Paused",
	"{position} / {total} seconds",
	"{position} of {total}",
}

func (l Language) BrowserMessages() string {
	if l == English {
		return "{}"
	}
	messages := make(map[string]string, len(browserSources))
	for _, source := range browserSources {
		messages[source] = l.T(source)
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		panic(err)
	}
	return string(raw)
}
