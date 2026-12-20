#!/usr/bin/env python3
"""Read one local PierOps handoff and write a review checklist to stdout."""

import argparse
from calendar import timegm
from datetime import datetime
import json
import re
import sys

LIMIT = 2 * 1024 * 1024
NS_PER_SECOND = 1_000_000_000
PATROL = {
    "completed": "采样完整", "partial": "部分采样", "running": "已领取，尚无完成记录",
    "interrupted": "中断", "cancelled": "已停用", "expired": "逾期",
    "stale": "版本变化", "unavailable": "无有效采样", "denied": "授权失效",
    "not_saved": "保存失败", "unknown": "状态未知", "none": "无记录",
}
COVERAGE = {"complete": "完整", "partial": "部分", "stale": "版本或规模不符", "unknown": "无证据"}
COUNTS = ("index", "revision", "members", "open_alerts", "unacknowledged",
          "remaining_rounds", "queued_or_sending", "retained_delivery_issues_24h")


def require(condition):
    if not condition:
        raise ValueError("invalid handoff")


def unique_object(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs))
    return obj


def count(value):
    require(type(value) is int and 0 <= value <= 2**63 - 1)
    return value


def utc_ns(value):
    require(isinstance(value, str) and re.fullmatch(
        r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?Z", value))
    # RFC3339Nano can exceed datetime's microsecond precision. Validate the
    # calendar separately and compare integer UTC nanoseconds without floats.
    whole, _, fraction = value[:-1].partition(".")
    seconds = timegm(datetime.fromisoformat(whole).utctimetuple())
    return seconds * NS_PER_SECOND + int(fraction.ljust(9, "0"))


def inspect_row(n, index, as_of_ns, max_age):
    allowed = set(COUNTS) | {"last_patrol", "coverage", "notifications_enabled", "stale_plan"}
    require(type(n) is dict and set(n) in (allowed, allowed | {"evidence"}))
    for key in COUNTS:
        count(n[key])
    require(n["index"] == index and n["revision"] > 0 and n["remaining_rounds"] <= 12)
    require(n["unacknowledged"] <= n["open_alerts"])
    require(type(n["notifications_enabled"]) is bool and type(n["stale_plan"]) is bool)
    require(not n["stale_plan"] or n["remaining_rounds"] > 0)
    require(n["last_patrol"] in PATROL)
    issues = []
    state, coverage = "unknown", "无证据"
    if "evidence" in n:
        e = n["evidence"]
        require(type(e) is dict and set(e) == {"saved_at", "revision", "samples", "members"})
        require(count(e["revision"]) > 0 and 0 < count(e["samples"]) <= count(e["members"]))
        age_ns = as_of_ns - utc_ns(e["saved_at"])
        if age_ns < 0:
            issues.append("核对 Hub 时钟")
        elif max_age and age_ns > max_age * 60 * NS_PER_SECOND:
            issues.append("快照超过指定时限")
        if e["revision"] != n["revision"] or e["members"] != n["members"]:
            state = "stale"
        else:
            state = "complete" if e["samples"] == e["members"] else "partial"
        coverage = f'{COVERAGE[state]} {e["samples"]}/{e["members"]} · rev {e["revision"]}'
    require(state == n["coverage"])
    if state != "complete":
        issues.append("重新采样")
    if n["open_alerts"]:
        issues.append("复核未关闭告警")
    if n["stale_plan"]:
        issues.append("复核旧版计划")
    if n["last_patrol"] not in {"completed", "running", "cancelled", "none"}:
        issues.append("检查巡检记录")
    if n["retained_delivery_issues_24h"]:
        issues.append("检查通知记录")
    if n["queued_or_sending"]:
        issues.append("核实待发送与在途项")
    action = "、".join(issues) or "无额外提示"
    return (f'| {index} | {n["revision"]} | {n["members"]} | {coverage} | '
            f'{n["unacknowledged"]}/{n["open_alerts"]} | {PATROL[n["last_patrol"]]} | '
            f'{n["remaining_rounds"]} | {n["retained_delivery_issues_24h"]} | {action} |')


def render(raw, max_age=None):
    require(len(raw) <= LIMIT)
    report = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_object)
    base = {"schema", "as_of", "networks"}
    require(type(report) is dict and set(report) in (base, base | {"background_paused"}))
    require(report["schema"] == "pierops.fabric.handoff.v1")
    require(type(report["networks"]) is list)
    as_of_ns = utc_ns(report["as_of"])
    paused = "未记录"
    if "background_paused" in report:
        require(type(report["background_paused"]) is bool)
        paused = "已暂停" if report["background_paused"] else "未暂停"
    items = [inspect_row(n, i, as_of_ns, max_age) for i, n in enumerate(report["networks"], 1)]
    lines = [
        "# PierOps Fabric 交接复核清单", "",
        f"Hub 读取时间 {report['as_of']} · 网络数 {len(items)} · 后台执行 {paused}",
        "", "序号仅适用于本报告。覆盖来自留存快照，无法证明当前连通性或验收通过。",
        "告警列为待确认数 / 未关闭数。通知异常仅统计过去 24 小时创建的留存记录。",
    ]
    if max_age:
        lines.append(f"快照时限为 {max_age} 分钟，按 Hub 读取时间与快照保存时间之差计算。")
    lines += ["", "| 序号 | rev | 成员 | 快照覆盖 | 告警 | 最近巡检 | 剩余轮数 | 通知异常 | 复核项 |",
              "|---|---|---|---|---|---|---|---|---|", *items]
    if not items:
        lines += ["", "本报告无网络记录。"]
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description="从本地 Fabric 交接 JSON 生成 Markdown 复核清单")
    parser.add_argument("file")
    parser.add_argument("--max-age-minutes", type=int, help="按快照保存时间标记需重新采样的记录")
    args = parser.parse_args()
    if args.max_age_minutes is not None and args.max_age_minutes <= 0:
        parser.error("时限必须为正整数")
    try:
        with open(args.file, "rb") as source:
            output = render(source.read(LIMIT + 1), args.max_age_minutes)
    except (OSError, ValueError, TypeError, RecursionError, OverflowError):
        print("无法读取或解析交接摘要。请检查文件大小、版本和字段一致性。", file=sys.stderr)
        return 2
    print(output)
    return 0


if __name__ == "__main__":
    sys.exit(main())
