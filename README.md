<p align="center"><img src="icon.png" width="110" alt="Servisas icon"></p>

<h1 align="center">Servisas</h1>

<p align="center"><b>Computer care and repair: clean up, speed up, and fix apps without reinstalling.</b><br>
Windows, Mac and Linux. Lithuanian, English and Russian. Free and open source.</p>

<p align="center"><a href="https://github.com/Vakajank-cy/servisas/releases/latest">Download</a></p>

<p align="center"><img src="docs/overview.png" width="700" alt="Servisas overview"></p>

## What it does

**Optimizer**
1. **Quick optimize**: one button finds and removes safe junk.
2. **Clean up**: temporary files, recycle bin, Chrome / Edge / Brave / Firefox / Opera cache, Discord and Teams cache, game shader cache, crash reports, Windows Update files and old logs. You see the size of each before cleaning; files in use are skipped.
3. **Startup apps**: turn apps on or off at startup with the same switches Task Manager uses (nothing is deleted).
4. **Running programs**: what uses the most memory, and close it (system processes are protected).
5. **Large files**: the biggest files in your folders, show them in the folder or move them to the recycle bin.
6. **Power plan**: switch between power saver, balanced and high performance.
7. **Overview**: system, processor, memory, every disk's free space, battery and time since the last restart, with tips.

**Repair my apps** (for every app from [my App Store](https://vakajank-cy.github.io/vakajank-cy-github-io/store/))
8. Finds my apps on this computer (installed with Nova Setup or portable `.exe`, Mac `.app`, Linux AppImage / .deb).
9. Compares each with the newest version and shows problems: missing or damaged program file, unfinished update, old version, big cache.
10. **Repair** step by step: close the frozen app, remove leftovers of an unfinished update, clear its cache, check the program file, make the Start menu shortcut again.
11. **Reset settings** (moved to a dated backup, not deleted) and **Restore settings** from a backup.
12. **Update** or **Reinstall** only as the last step: downloads the newest version and starts the installer.
13. Open the app or its folder.

**System repair**
14. Clear DNS, restart Explorer / Finder, reset the network.
15. Check and repair system files (SFC, DISM), check the disk (CHKDSK), disk health.
16. Battery report, create a restore point, open Windows Update, Storage Sense and troubleshooters.
17. **Internet check**: DNS, websites and speed.
18. Updates itself (Windows) and runs without installation.

Tools that need administrator rights open their own window, and Windows asks first.

## Download

| Computer | File |
| --- | --- |
| Windows 10 / 11 | `Servisas.exe` (no installation) |
| Mac | `Servisas-x.y.z-mac-arm64.zip` (Apple chip) or `-mac-x64.zip` (Intel) |
| Linux | `.AppImage` or `.deb` |

## How it works

One small Go program. On Windows it shows its page in a WebView2 window; on a Mac or Linux it opens the same page in an app window of Chrome, Edge, Chromium or Brave. The page talks only to the program on `127.0.0.1` with a secret key. The list of my apps and their newest versions comes from the App Store's `apps.json`.

```bash
go test ./...
GOOS=windows go build -ldflags "-H windowsgui" -o Servisas.exe .
go build .   # Mac or Linux
```

## Lietuviškai

**Servisas** – kompiuterio priežiūra ir taisymas: šiukšlių valymas, paleidimo programos, dideli failai, veikiančios programos, energijos planas, Windows taisymo įrankiai (DNS, tinklas, SFC, DISM, diskas) ir Vakario programų taisymas be perinstaliavimo: uždaro užstrigusią programą, išvalo talpyklą, pašalina neužbaigto atnaujinimo failus, atkuria nuorodą, atstato nustatymus (su atsargine kopija). Perinstaliuoti – tik paskutinis žingsnis.

## License

[MIT](LICENSE) © 2026 Vakaris Jonas Jankauskas
