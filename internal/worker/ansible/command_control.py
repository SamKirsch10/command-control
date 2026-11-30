# command-control callback plugin: records task results and the play recap
# as JSON lines in $COMMAND_CONTROL_EVENTS, so the worker can report results
# per node and turn set_stats data into step outputs. The normal stdout
# callback keeps printing the usual output.
from __future__ import annotations

import json
import os

from ansible.plugins.callback import CallbackBase

DOCUMENTATION = """
name: command_control
type: aggregate
short_description: Records results for command-control
description: Writes task results and the play recap as JSON lines to $COMMAND_CONTROL_EVENTS.
"""


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "aggregate"
    CALLBACK_NAME = "command_control"
    CALLBACK_NEEDS_ENABLED = True

    def __init__(self):
        super().__init__()
        path = os.environ.get("COMMAND_CONTROL_EVENTS")
        self._out = open(path, "a", buffering=1) if path else None

    def _emit(self, **event):
        if self._out is not None:
            self._out.write(json.dumps(event, default=str) + "\n")

    def _result(self, status, result):
        r = result._result
        self._emit(
            event="result",
            status=status,
            host=result._host.get_name(),
            task=result.task_name,
            changed=bool(r.get("changed", False)),
            msg=str(r.get("msg", ""))[:2000],
        )

    def v2_runner_on_ok(self, result):
        self._result("ok", result)

    def v2_runner_on_failed(self, result, ignore_errors=False):
        self._result("ignored" if ignore_errors else "failed", result)

    def v2_runner_on_skipped(self, result):
        self._result("skipped", result)

    def v2_runner_on_unreachable(self, result):
        self._result("unreachable", result)

    def v2_playbook_on_stats(self, stats):
        hosts = {h: stats.summarize(h) for h in sorted(stats.processed.keys())}
        self._emit(event="stats", hosts=hosts, custom=stats.custom)
        if self._out is not None:
            self._out.close()
            self._out = None
