# Flock render prototype

<img src="Resources/Flock.png" width="128" alt="Three crystal birds flying on a deep blue tile">

A first working Blender frame scheduler for macOS and Windows workers. It can make a separate packed copy of a trusted project using Blender’s **Pack Resources** operation. This prototype does not collect external caches, fonts, or linked dependencies that Blender cannot pack.

## Render on this Mac

```bash
go build -o dist/flock-render .
dist/flock-render pack --project scene.blend --output packed.blend
dist/flock-render render --project packed.blend --output renders --frames 1:24
```

`scripts/build.sh` builds every version at once on a Mac: one Mac binary for Intel and Apple Silicon, and Windows executables for x64 and ARM.

On Windows set `FLOCK_BLENDER` to the Blender executable if it is not on `PATH`, or pass `--blender`. The coordinator and workers require the same Blender version. `--local-workers 2` uses two processes on the same device; the default is one to avoid memory pressure.

For a one-click workflow, install `blender/flock_render.py` from **Preferences → Add-ons → Install from Disk**, enable it, and set the Flock executable in the add-on preferences. Open **Output Properties → Flock → Render with Flock** after saving. The add-on makes a temporary packed copy, submits the scene's frame range, and writes frames and a job log into `Flock Renders` beside the set.

## Use your own SSH-configured workers

Install the appropriate binary on each device as `flock-render` (`flock-render.exe` on Windows) on that user's `PATH`. Set up ordinary OpenSSH access first and verify the host keys through your usual SSH setup. SSH uses the existing account and pinned known hosts: Flock launches no network listener.

```bash
dist/flock-render render --project packed.blend --output renders --frames 1:24 \
  --ssh gpu-pc,mac-mini --no-local
```

Each connected worker receives the packed set once per run. Frames are assigned as workers become available; an errored worker is dropped and its frame is rescheduled if another worker is still available. Completed PNGs are checked and published atomically without replacing existing frames. Blender auto-run scripts are disabled. Workers are **not OS-sandboxed** in this prototype: only render scenes from yourself or another trusted author under an ordinary user account.

To resume an interrupted job, rerun the same render command with `--resume`. Flock checks the output directory's job manifest against the scene, Blender version, frame range, and packing mode, then skips valid finished frames. It stops if a frame is incomplete or the directory belongs to a different job.

Workers stop a stuck Blender frame after two hours by default. Pass `--frame-timeout 45m` or another whole-second duration to change the limit. Use an updated worker build for this setting to take effect.

### Current scope

- CLI and Blender add-on, PNG sequences, existing SSH identities and explicit hosts.
- No discovery, six-digit pairing, mTLS service, asset cache across jobs or standalone GUI.
- A two-frame Blender render split across a local worker and an actual loopback OpenSSH worker was verified on macOS. The Windows binary is cross-compiled; a render across two physical machines has not been verified.
