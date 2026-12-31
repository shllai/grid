"""Fake Linear GraphQL endpoint for the plan-composable-verbs CLI demo.

Usage: plan-composable-verbs-linear.py <port>
"""
import json
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

PROJECTS = {
    "p-main": {
        "id": "p-main",
        "name": "Demo Plan",
        "slugId": "573761b6c268",
        "state": "started",
        "description": "Main backlog consolidation project",
        "content": "## Goal\nConsolidate backlog.\n",
        "url": "https://linear.app/demo/project/demo-plan-573761b6c268",
        "updatedAt": "2026-12-31T10:00:00Z",
        "teams": [{"id": "t1", "key": "DEMO", "name": "Demo"}],
        "labels": ["plan"],
        "milestones": [],
    }
}

WORKSPACE_LABELS = {
    "plan": {"id": "pl-plan", "name": "plan", "color": "#22c55e"},
}

PROJECT_STATUSES = [
    {"id": "ps-backlog", "name": "Backlog", "type": "backlog"},
    {"id": "ps-planned", "name": "Planned", "type": "planned"},
    {"id": "ps-started", "name": "In Progress", "type": "started"},
]

TEAM_STATES = [
    {"id": "st-backlog", "name": "Backlog", "type": "backlog"},
    {"id": "st-todo", "name": "Todo", "type": "unstarted"},
    {"id": "st-prog", "name": "In Progress", "type": "started"},
    {"id": "st-done", "name": "Done", "type": "completed"},
    {"id": "st-canceled", "name": "Canceled", "type": "canceled"},
]

ISSUES = {
    "DEMO-1": {
        "id": "iss-1",
        "identifier": "DEMO-1",
        "title": "Unified planning verbs",
        "description": "Core tracking issue (https://example.com/core-spec).",
        "url": "https://linear.app/demo/issue/DEMO-1",
        "projectId": "p-main",
        "stateId": "st-todo",
        "milestoneId": "",
        "blocks": [],
        "comments": [],
    },
    "DEMO-2": {
        "id": "iss-2",
        "identifier": "DEMO-2",
        "title": "Duplicate milestone CLI idea",
        "description": "See [notes](https://example.com/milestone-notes) and https://example.com/core-spec.",
        "url": "https://linear.app/demo/issue/DEMO-2",
        "projectId": "p-main",
        "stateId": "st-todo",
        "milestoneId": "",
        "blocks": ["DEMO-3"],
        "comments": [
            {"id": "cm-0", "body": "Prototype link: https://example.com/prototype-v1."}
        ],
    },
    "DEMO-3": {
        "id": "iss-3",
        "identifier": "DEMO-3",
        "title": "Follow-up integration tests",
        "description": "Context issue for relate/unrelate.",
        "url": "https://linear.app/demo/issue/DEMO-3",
        "projectId": "p-main",
        "stateId": "st-backlog",
        "milestoneId": "",
        "blocks": [],
        "comments": [],
    },
    "DEMO-4": {
        "id": "iss-4",
        "identifier": "DEMO-4",
        "title": "Legacy monolithic plan command",
        "description": "Old design doc https://example.com/legacy-design.",
        "url": "https://linear.app/demo/issue/DEMO-4",
        "projectId": "p-main",
        "stateId": "st-todo",
        "milestoneId": "",
        "blocks": [],
        "comments": [],
    },
}

RELATIONS = []
SEQ = [0]


def next_id(prefix):
    SEQ[0] += 1
    return f"{prefix}-{SEQ[0]}"


def find_project(ref):
    for p in PROJECTS.values():
        if p["id"] == ref or p["slugId"] == ref:
            return p
    return None


def find_issue(ref):
    for iss in ISSUES.values():
        if iss["identifier"].upper() == ref.upper() or iss["id"] == ref:
            return iss
    return None


def proj_node(p):
    return {
        "id": p["id"],
        "name": p["name"],
        "slugId": p["slugId"],
        "state": p["state"],
        "description": p["description"],
        "content": p["content"],
        "url": p["url"],
        "updatedAt": p["updatedAt"],
        "teams": {"nodes": p["teams"]},
        "labels": {"nodes": [WORKSPACE_LABELS.get(l, {"id": "pl-" + l, "name": l}) for l in p["labels"]]},
        "projectMilestones": {"nodes": p["milestones"]},
    }


def iss_node(iss):
    p = PROJECTS.get(iss["projectId"])
    st = next((s for s in TEAM_STATES if s["id"] == iss["stateId"]), TEAM_STATES[1])
    ms_obj = None
    if p and iss["milestoneId"]:
        ms_obj = next(({"id": m["id"], "name": m["name"]} for m in p["milestones"] if m["id"] == iss["milestoneId"]), None)

    rels = []
    invs = []
    for bkey in iss["blocks"]:
        dst = find_issue(bkey)
        if dst:
            rels.append({"id": f"blk-{iss['identifier']}-{dst['identifier']}", "type": "blocks", "relatedIssue": {"id": dst["id"], "identifier": dst["identifier"]}})
    for r in RELATIONS:
        if r["srcId"] == iss["id"]:
            dst = find_issue(r["dstId"])
            if dst:
                rels.append({"id": r["id"], "type": r["type"], "relatedIssue": {"id": dst["id"], "identifier": dst["identifier"]}})
        if r["dstId"] == iss["id"]:
            src = find_issue(r["srcId"])
            if src:
                invs.append({"id": r["id"], "type": r["type"], "issue": {"id": src["id"], "identifier": src["identifier"]}})

    cms = [{"id": c["id"], "body": c["body"], "createdAt": "2026-12-31T10:00:00Z", "updatedAt": "2026-12-31T10:00:00Z"} for c in iss["comments"]]
    return {
        "id": iss["id"],
        "identifier": iss["identifier"],
        "title": iss["title"],
        "description": iss["description"],
        "url": iss["url"],
        "updatedAt": "2026-12-31T10:00:00Z",
        "team": {"id": "t1", "key": "DEMO", "name": "Demo"},
        "project": {"id": p["id"], "slugId": p["slugId"], "name": p["name"]} if p else None,
        "state": st,
        "projectMilestone": ms_obj,
        "children": {"nodes": []},
        "labels": {"nodes": [{"name": "build", "parent": {"name": "kind"}}]},
        "relations": {"nodes": rels},
        "inverseRelations": {"nodes": invs},
        "comments": {"nodes": cms},
    }


def answer(query, variables):
    inputs = variables.get("input") or {}
    if "viewer" in query:
        return {"viewer": {"id": "u1", "name": "Demo User", "email": "demo@shll.ai", "organization": {"id": "org-demo", "urlKey": "demo", "name": "Demo Org"}}}
    if "projectCreate(" in query:
        slug = "aabbccddeeff"
        pid = next_id("proj")
        p = {
            "id": pid,
            "name": inputs.get("name", "New Plan"),
            "slugId": slug,
            "state": "planned" if inputs.get("statusId") == "ps-planned" else "backlog",
            "description": inputs.get("description", ""),
            "content": inputs.get("content", ""),
            "url": f"https://linear.app/demo/project/new-{slug}",
            "updatedAt": "2026-12-31T10:00:00Z",
            "teams": [{"id": "t1", "key": "DEMO", "name": "Demo"}],
            "labels": ["plan"] if inputs.get("labelIds") else [],
            "milestones": [],
        }
        PROJECTS[pid] = p
        return {"projectCreate": {"success": True, "project": proj_node(p)}}
    if "projectMilestoneCreate(" in query:
        p = find_project(inputs.get("projectId", ""))
        m = {
            "id": next_id("ms"),
            "name": inputs.get("name", ""),
            "description": inputs.get("description", ""),
            "targetDate": inputs.get("targetDate", ""),
            "sortOrder": inputs.get("sortOrder", 1.0),
        }
        if p:
            p["milestones"].append(m)
        return {"projectMilestoneCreate": {"success": True, "projectMilestone": m}}
    if "bySlug:" in query:
        p = find_project(variables.get("ref", ""))
        return {"bySlug": {"nodes": [proj_node(p)] if p else []}}
    if "project(id:" in query:
        p = find_project(variables.get("id", ""))
        return {"project": proj_node(p) if p else None}
    if "projectStatuses(" in query:
        return {"projectStatuses": {"nodes": PROJECT_STATUSES}}
    if "projectLabels(" in query:
        return {"projectLabels": {"nodes": list(WORKSPACE_LABELS.values())}}
    if "teams(first:" in query:
        return {"teams": {"nodes": [{"id": "t1", "key": "DEMO", "name": "Demo"}]}}
    if "team(id:" in query:
        return {"team": {"id": "t1", "key": "DEMO", "states": {"nodes": TEAM_STATES}, "labels": {"nodes": []}}}
    if "issue(id:" in query:
        iss = find_issue(variables.get("id", ""))
        return {"issue": iss_node(iss) if iss else None}
    if "issueUpdate(" in query:
        iss = find_issue(variables.get("id", ""))
        if iss:
            if "projectMilestoneId" in inputs:
                iss["milestoneId"] = inputs["projectMilestoneId"] or ""
            if "stateId" in inputs:
                iss["stateId"] = inputs["stateId"]
        return {"issueUpdate": {"success": True, "issue": iss_node(iss)}}
    if "commentCreate(" in query:
        iss = find_issue(inputs.get("issueId", ""))
        cm = {"id": next_id("cm"), "body": inputs.get("body", ""), "createdAt": "2026-12-31T10:00:00Z", "updatedAt": "2026-12-31T10:00:00Z"}
        if iss:
            iss["comments"].append(cm)
        return {"commentCreate": {"success": True, "comment": cm}}
    if "issueRelationCreate(" in query:
        r = {"id": next_id("rel"), "type": inputs.get("type", "related"), "srcId": inputs.get("issueId", ""), "dstId": inputs.get("relatedIssueId", "")}
        RELATIONS.append(r)
        return {"issueRelationCreate": {"success": True, "issueRelation": {"id": r["id"]}}}
    if "issueRelationDelete(" in query:
        rid = variables.get("id", "")
        RELATIONS[:] = [r for r in RELATIONS if r["id"] != rid]
        return {"issueRelationDelete": {"success": True}}
    return None


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        data = answer(body["query"], body.get("variables") or {})
        payload = json.dumps({"data": data} if data is not None else {"errors": [{"message": "unexpected query"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, *args):
        pass


HTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
