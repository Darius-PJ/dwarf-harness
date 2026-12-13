"""Run exactly the host's pinned unittest inventory, without discovery."""
import os
import sys

_frames_fd = os.dup(1)
os.set_inheritable(_frames_fd, False)
os.dup2(2, 1)

import importlib
import importlib.util
import json
import traceback
import unittest

CANARY = "dwarf_canary_v1.py::DwarfCanaryV1.test_dwarf_canary_v1"
_sequence = 0
_nonce = ""


def frame(event, **fields):
    global _sequence
    _sequence += 1
    body = dict(version=1, seq=_sequence, nonce=_nonce, event=event, **fields)
    data = (json.dumps(body, separators=(",", ":"), ensure_ascii=True) + "\n").encode()
    while data:
        data = data[os.write(_frames_fd, data):]


class Result(unittest.TestResult):
    def __init__(self, names):
        super().__init__()
        self.names = names
        self.current = None
        self.stopped = 0

    def startTest(self, test):
        super().startTest(test)
        self.current = self.names[id(test)]
        frame("test_start", name=self.current)

    def stopTest(self, test):
        super().stopTest(test)
        frame("test_stop", name=self.current)
        self.stopped += 1
        self.current = None

    def report(self, kind, err=None):
        if err is not None:
            traceback.print_exception(*err, file=sys.stderr)
        if self.current is None:
            frame("fixture", kind=kind)
            return
        fields = dict(name=self.current, kind=kind,
                      exception="" if err is None else err[0].__name__)
        if self.current == CANARY:
            fields["message"] = "" if err is None else str(err[1])
        frame("result", **fields)

    def addSuccess(self, test):
        super().addSuccess(test)
        self.report("success")

    def addFailure(self, test, err):
        super().addFailure(test, err)
        self.report("failure", err)

    def addError(self, test, err):
        super().addError(test, err)
        self.report("error", err)

    def addSkip(self, test, reason):
        super().addSkip(test, reason)
        self.report("skip")

    def addExpectedFailure(self, test, err):
        super().addExpectedFailure(test, err)
        self.report("expected_failure", err)

    def addUnexpectedSuccess(self, test):
        super().addUnexpectedSuccess(test)
        self.report("unexpected_success")

    def addSubTest(self, test, subtest, err):
        super().addSubTest(test, subtest, err)
        kind = "sub_success"
        if err is not None:
            kind = "sub_failure" if isinstance(err[1], test.failureException) else "sub_error"
        self.report(kind, err)


def finish(result, code):
    frame("end", tests_stopped=result.stopped, tests_run=result.testsRun,
          failures=len(result.failures), errors=len(result.errors),
          skipped=len(result.skipped), expected_failures=len(result.expectedFailures),
          unexpected_successes=len(result.unexpectedSuccesses), code=code)
    sys.stdout.flush()
    sys.stderr.flush()
    os._exit(code)


def main():
    global _nonce
    with open(sys.argv[1], encoding="utf-8") as source:
        plan = json.load(source)
    directory = os.path.dirname(os.path.abspath(sys.argv[1]))

    def plan_path(value):
        return value if os.path.isabs(value) else os.path.normpath(os.path.join(directory, value))

    plan["import_roots"] = [plan_path(value) for value in plan["import_roots"]]
    for node in plan["inventory"]:
        node["file"] = plan_path(node["file"])
    plan["bytecode_cache"] = plan_path(plan["bytecode_cache"])
    plan["canary"] = plan_path(plan["canary"])
    _nonce = plan["nonce"]
    result = Result({})
    try:
        frame("start", pid=os.getpid(), implementation=sys.implementation.name,
              toolchain_version=sys.version, isolated=bool(sys.flags.isolated),
              no_site=bool(sys.flags.no_site), no_bytecode=bool(sys.dont_write_bytecode))
        if (sys.implementation.name != "cpython" or sys.version != plan["toolchain_version"]
                or not sys.flags.isolated or not sys.flags.no_site or not sys.dont_write_bytecode):
            frame("refused")
            finish(result, 3)
        sys.pycache_prefix = plan["bytecode_cache"]
        sys.path[:0] = plan["import_roots"]
        tests = []
        names = {}
        failed = False
        for node in plan["inventory"]:
            try:
                module = importlib.import_module(node["module"])
                if module.__file__ is None or os.path.normcase(os.path.abspath(module.__file__)) != os.path.normcase(os.path.abspath(node["file"])):
                    raise ValueError("inventory file mismatch")
                cls = module
                for part in node["class"].split("."):
                    cls = getattr(cls, part)
                if (not isinstance(cls, type) or not issubclass(cls, unittest.TestCase)
                        or cls.__module__ != node["module"] or cls.__qualname__ != node["class"]):
                    raise ValueError("inventory class mismatch")
                test = cls(node["method"])
                tests.append(test)
                names[id(test)] = node["name"]
            except BaseException:
                traceback.print_exc(file=sys.stderr)
                frame("load_error", name=node["name"])
                failed = True
        if failed:
            finish(result, 2)
        spec = importlib.util.spec_from_file_location("_dwarf_canary_v1", plan["canary"])
        if spec is None or spec.loader is None:
            raise ImportError("canary loader unavailable")
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        canary = module.DwarfCanaryV1("test_dwarf_canary_v1")
        names[id(canary)] = CANARY
        tests.append(canary)
        result.names = names
        frame("loaded", names=[node["name"] for node in plan["inventory"]])
        unittest.TestSuite(tests).run(result)
        finish(result, 1)
    except BaseException:
        traceback.print_exc(file=sys.stderr)
        frame("driver_error")
        finish(result, 4)


if __name__ == "__main__":
    main()
