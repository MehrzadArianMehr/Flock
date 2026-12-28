<a href="https://github.com/MehrzadArianMehr/Flock/releases/latest"><img src="docs/readme/hero.png" width="100%" alt="Flock. All your computers. One render."></a>

<p align="center">
  <a href="https://github.com/MehrzadArianMehr/Flock/releases/latest">Download ›</a>&nbsp;&nbsp;&nbsp;&nbsp;<a href="#start">How to start ›</a>
  <br>
  <sub>macOS 15 or later · Intel and Apple Silicon · <code>flock-render</code> also runs on Windows</sub>
</p>

<p align="center">
  <img src="docs/readme/stat-1.png" width="49%" alt="">
  <img src="docs/readme/stat-2.png" width="49%" alt="">
</p>

<br>

Renders the frames of your projects on this Mac and your other computers, and goes on where it stopped.

## What it does

- **Works with your renderer.** Drop a project on Flock and it picks the right one. For many projects it fills in the frames too.
- **Shares the frames.** Each computer gets new frames as soon as it is free.
- **Goes on where it stopped.** Finished frames are checked and kept. Stop, quit or lose power, then choose **Go On**.
- **Deals with trouble.** A failed group is tried again frame by frame. A computer that fails three times in a row is left out.
- **Never overwrites.** Each render gets its own folder beside the project.
- **Shows every frame.** Its picture appears as soon as it is saved.

## Renderers

| Renderer | Files | Tested with |
|---|---|---|
| Blender | `.blend` | Blender 4.5 |
| After Effects | `.aep` `.aepx` | After Effects 2024 |
| Cinema 4D | `.c4d` | a stand-in |
| Maya, with any renderer installed in it | `.ma` `.mb` | a stand-in |
| 3ds Max, on Windows only | `.max` | a stand-in |
| Houdini | `.hip` `.hipnc` `.hiplc` | a stand-in |
| Karma and other Hydra renderers | `.usd` `.usda` `.usdc` `.usdz` | a stand-in |
| Nuke | `.nk` `.nknc` | a stand-in |
| Natron | `.ntp` | a stand-in |
| V-Ray Standalone | `.vrscene` | a stand-in |
| Arnold, Redshift | `.ass`, `.rs`, one file per frame | a stand-in |
| Mitsuba, LuxCore | `.xml`, `.cfg`, one file per frame | a stand-in |
| POV-Ray | `.pov` | a stand-in |
| Fusion Studio | `.comp`, saves where its Savers say | a stand-in |
| Unreal Engine | `.uproject`, saves where its queue says | a stand-in |

"A stand-in" means that Flock's commands follow the maker's documentation and were tested with a small program in the renderer's place, not with the renderer itself. If one doesn't work for you, please open an issue.

Premiere Pro and Media Encoder are missing because they can't render from a command line.

### Add your own

Any renderer with a command line can join. Choose **Renderers › Edit List** and describe it:

```json
[
  {
    "id": "my-renderer",
    "name": "My Renderer",
    "files": ["myscene"],
    "kind": "range",
    "formats": ["png", "exr"],
    "command": ["my-renderer"],
    "args": [["--scene", "{project}", "--from", "{first}", "--to", "{last}", "--out", "{stem}%04d.{ext}"]]
  }
]
```

`kind` is `range` for scenes that hold many frames, `still` for one file per frame, and `project` for projects that decide themselves where to save. On other computers, put the same `renderers.json` in Flock's settings folder.

## Start

1. Download Flock from [Releases](https://github.com/MehrzadArianMehr/Flock/releases/latest), or build it as described below.
2. Drop a project on its window.
3. Check the frames and choose **Render**.

The first time you open it, macOS may block it because it isn't notarized by Apple. Then choose **System Settings › Privacy & Security › Open Anyway**. Updates from inside the app don't ask again.

Flock keeps itself up to date: a few times a day it asks GitHub for a new version, checks the download's checksum and signature, and installs it when nothing renders and you're not using the app. Turn this off, or check by hand, in **Settings**.

## More computers

Flock reaches other computers through SSH. Each one needs:

- SSH access with a key and no password, from an address you have connected to before
- the same version of the renderer
- `flock-render`, or `flock-render.exe` on Windows, on the `PATH`

Add it under **Computers** and choose **Ask** to see whether it is ready. Flock sends a packed copy of a Blender project. For other apps it sends the project file, or its whole folder if you choose so. Files outside that folder must be on the other computer already.

Projects can contain scripts, and renderers run them. Only render projects you trust. Blender's automatic scripts are off.

## In Blender

Install `blender/flock_render.py` with **Preferences › Add-ons › Install from Disk**. Then choose **Output Properties › Flock › Render with Flock**.

## Command line

```bash
flock-render render --project scene.blend --output renders --frames 1:240
flock-render render --project shot.aep --output renders --frames 0:99 --set comp="Main" --ssh render-pc,mac-mini
```

Add `--resume` to go on with a render. `flock-render renderers` lists the renderers and their settings, `flock-render info` shows what a project holds, and `flock-render check` asks a computer whether it is ready.

## Build

You need Go 1.23 and the Command Line Tools for Xcode 16.

```bash
scripts/build-app.sh     # dist/Flock.app
scripts/build.sh         # flock-render for macOS and Windows
```

Tests: `go test ./...` and `swift run --package-path mac flock-check`.

## Not tested yet

A render shared by two separate computers, and running on Windows or on a Mac with Apple Silicon. Two workers on one Mac, one of them through a local stand-in for SSH, were tested.

## License

© 2026 Mehrzad ArianMehr. All rights reserved. You can use the releases and build the source for personal use. Copying, redistributing or reusing the code in another product requires written permission. See [LICENSE](LICENSE).
