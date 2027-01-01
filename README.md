# Dux Calendar (dcal)

![A week in Dux Calendar with events from several calendars](docs/screenshots/calendar.png)

[![GitHub stars](https://img.shields.io/github/stars/duxlabs-dev/dux-calendar?style=for-the-badge&labelColor=101418&color=ffd700)](https://github.com/duxlabs-dev/dux-calendar/stargazers)
[![GitHub License](https://img.shields.io/github/license/duxlabs-dev/dux-calendar?style=for-the-badge&labelColor=101418&color=b9c8da)](https://github.com/duxlabs-dev/dux-calendar/blob/master/LICENSE)
[![AUR version (bin)](<https://img.shields.io/aur/version/dux-calendar-bin?style=for-the-badge&labelColor=101418&color=9ccbfb&label=AUR%20(bin)>)](https://aur.archlinux.org/packages/dux-calendar-bin)
[![AUR version (git)](<https://img.shields.io/aur/version/dux-calendar-git?style=for-the-badge&labelColor=101418&color=9ccbfb&label=AUR%20(git)>)](https://aur.archlinux.org/packages/dux-calendar-git)
[![Flathub version](https://img.shields.io/flathub/v/com.danklinux.dankcalendar?style=for-the-badge&labelColor=101418&color=9ccbfb&label=Flathub)](https://flathub.org/apps/com.danklinux.dankcalendar)
[![Discord](https://img.shields.io/badge/discord-join?style=for-the-badge&logo=discord&logoColor=ffffff&label=discord&labelColor=101418&color=5865f2)](https://discord.gg/ppWTpKmPgT)
[![Ko-Fi donate](https://img.shields.io/badge/donate-kofi?style=for-the-badge&logo=ko-fi&logoColor=ffffff&label=ko-fi&labelColor=101418&color=f16061&link=https%3A%2F%2Fko-fi.com%2Fduxlabs)](https://ko-fi.com/duxlabs)

Calendar from Dux Labs

You can point `dcal` at a folder of `.ics` files and call it a day. You can also add Google, Microsoft, iCloud and other CalDAV accounts and see everything on the same calendar.

Closing the window leaves sync and reminders running. You don't need DMS.

## Install

Install [the package for your distro](https://duxlabs.dev/docs/dcal/installation) or grab `dcal` for Linux or FreeBSD from [Releases](https://github.com/duxlabs-dev/dux-calendar/releases).

On Linux you can also use Flatpak. Dux Calendar is still on Flathub under its original app ID.

```sh
flatpak install flathub com.danklinux.dankcalendar
flatpak run com.danklinux.dankcalendar
```

### Dependencies

The Flatpak includes [dux-qt-runtime](https://github.com/duxlabs-dev/dux-qt-runtime). If you download the standalone binary, you'll need to install the runtime separately. The examples below use the native `dcal` command.

## Usage

### CLI

```sh
mkdir -p ~/Calendars/Personal
dcal account add local ~/Calendars/Personal
dcal show --view week
```

To add another account, use `dcal account add google`, `dcal account add microsoft` or `dcal account add caldav`. The [account guide](https://duxlabs.dev/docs/dcal/accounts) covers iCloud too.

`dcal open invite.ics` lets you look at an invitation before importing it. `dcal toggle` makes a handy keybind.

## Credits

Dux Calendar uses Quickshell through dux-qt-runtime, the Dux widgets, Ent and Huma.

## Contributing

For sync questions, [open an issue](https://github.com/duxlabs-dev/dux-calendar/issues) and mention the provider. Leave out personal calendar data. PRs are welcome. Run `make test` and include a screenshot or video if you changed the UI. See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE) · Copyright © 2025–2027 Dux Labs

### OAuth client credentials

This repository includes a Google OAuth client and a Microsoft app registration so
`dcal account add google` and `dcal account add microsoft` work out of the box.
Distribution packages built from this repository (AUR, Flathub, Fedora, Debian, Nix,
and the like) are welcome to ship them unchanged. No special permission is needed to
package or redistribute Dux Calendar.

These credential strings identify the upstream Dux Calendar application to Google and
Microsoft. They are not authorized for use by forks, rebranded builds, or unrelated
applications. Under [Google's API Services Terms](https://developers.google.com/terms)
and Microsoft's identity platform terms, such projects must register their own OAuth
clients and supply them at build time via `-ldflags -X`, at runtime via
`DANKCAL_GOOGLE_CLIENT_ID` / `DANKCAL_GOOGLE_CLIENT_SECRET` /
`DANKCAL_MICROSOFT_CLIENT_ID`, or in-app via the custom OAuth client option.
