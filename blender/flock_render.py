bl_info = {
    "name": "Render with Flock",
    "author": "Flock",
    "version": (0, 2, 0),
    "blender": (4, 2, 0),
    "location": "Properties > Output > Flock",
    "category": "Render",
}

import pathlib
import shutil
import subprocess
import tempfile

import bpy
from bpy.props import BoolProperty, StringProperty


_job = None
_state = "Ready"
_log = None


def _find_flock():
    """The flock-render on the PATH, or the one inside Flock for Mac."""
    found = shutil.which("flock-render")
    places = [folder / "Flock.app/Contents/MacOS/flock-render" for folder in (pathlib.Path("/Applications"), pathlib.Path.home() / "Applications")]
    return found or next((str(place) for place in places if place.is_file()), None)


def _poll_job():
    global _job, _state
    if _job is None:
        return None
    code = _job.poll()
    if code is None:
        return 0.6
    _state = "Finished" if code == 0 else f"Render failed · exit {code}"
    _job = None
    for screen in bpy.data.screens:
        for area in screen.areas:
            if area.type == "PROPERTIES":
                area.tag_redraw()
    return None


class FlockPreferences(bpy.types.AddonPreferences):
    bl_idname = __package__ or __name__

    executable: StringProperty(name="Flock CLI", subtype="FILE_PATH")
    hosts: StringProperty(name="SSH hosts", description="Comma-separated hosts already configured in OpenSSH")
    remote_only: BoolProperty(name="Only use the SSH workers", default=False)

    def draw(self, context):
        self.layout.prop(self, "executable")
        self.layout.prop(self, "hosts")
        self.layout.prop(self, "remote_only")


class FLOCK_OT_Render(bpy.types.Operator):
    bl_idname = "render.flock_submit"
    bl_label = "Render with Flock"
    bl_description = "Pack a temporary copy and render the scene's frame range"

    @classmethod
    def poll(cls, _context):
        return _job is None

    def execute(self, context):
        global _job, _state, _log
        # Blender's background mode can report is_dirty even immediately
        # after opening a set. The runner only ever receives the saved file.
        if not bpy.data.filepath or (not bpy.app.background and bpy.data.is_dirty):
            self.report({"ERROR"}, "Save your Blender file before submitting it.")
            return {"CANCELLED"}
        addon = context.preferences.addons.get(FlockPreferences.bl_idname)
        prefs = addon.preferences if addon else None
        executable = bpy.path.abspath(prefs.executable) if prefs and prefs.executable else _find_flock()
        if not executable:
            self.report({"ERROR"}, "Set the Flock CLI path in add-on preferences.")
            return {"CANCELLED"}
        scene = context.scene
        if scene.frame_start < 0 or scene.frame_step != 1:
            self.report({"ERROR"}, "Flock needs a frame range from 0 or later, with a step of 1.")
            return {"CANCELLED"}

        project = pathlib.Path(bpy.data.filepath)
        output = project.parent / "Flock Renders" / project.stem
        command = [
            executable, "render", "--pack", "--blender", bpy.app.binary_path,
            "--project", str(project), "--output", str(output),
            "--frames", f"{scene.frame_start}:{scene.frame_end}",
            # Goes on where an earlier render stopped; changes nothing in a new folder.
            "--resume",
        ]
        if prefs and prefs.hosts.strip():
            command += ["--ssh", prefs.hosts.strip()]
        if prefs and prefs.remote_only:
            command.append("--no-local")

        try:
            output.mkdir(parents=True, exist_ok=True)
            with tempfile.NamedTemporaryFile(prefix="flock-", suffix=".log", dir=output.parent, delete=False) as log:
                _log = log.name
                _job = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT)
        except OSError as error:
            self.report({"ERROR"}, str(error))
            return {"CANCELLED"}
        _state = "Rendering"
        bpy.app.timers.register(_poll_job)
        return {"FINISHED"}


class FLOCK_PT_Output(bpy.types.Panel):
    bl_label = "Flock"
    bl_space_type = "PROPERTIES"
    bl_region_type = "WINDOW"
    bl_context = "output"

    def draw(self, _context):
        self.layout.operator(FLOCK_OT_Render.bl_idname)
        self.layout.label(text=_state)
        if _log:
            self.layout.label(text=f"Log: Flock Renders/{pathlib.Path(_log).name}")


_classes = (FlockPreferences, FLOCK_OT_Render, FLOCK_PT_Output)


def register():
    for item in _classes:
        bpy.utils.register_class(item)
    if _job is not None and not bpy.app.timers.is_registered(_poll_job):
        bpy.app.timers.register(_poll_job)


def unregister():
    if bpy.app.timers.is_registered(_poll_job):
        bpy.app.timers.unregister(_poll_job)
    for item in reversed(_classes):
        bpy.utils.unregister_class(item)
