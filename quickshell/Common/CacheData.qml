pragma Singleton
pragma ComponentBehavior: Bound

import QtQuick
import Quickshell
import Quickshell.Io
import qs.DCommon.Common as DC

Singleton {
    id: root

    property alias fileBrowserSettings: adapter.fileBrowserSettings
    property alias sidebarWidths: adapter.sidebarWidths
    property alias taskNotesHeight: adapter.taskNotesHeight

    function saveCache() {
        store.save();
    }

    function flush() {
        store.flush();
    }

    Component.onCompleted: store.read()

    DC.JsonStore {
        id: store

        name: "cache"
        path: Paths.strip(Paths.cache) + "/cache.json"

        adapter: JsonAdapter {
            id: adapter

            property var fileBrowserSettings: ({})
            property var sidebarWidths: ({})
            property real taskNotesHeight: 0
        }
    }
}
