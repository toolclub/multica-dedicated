#!/usr/bin/env python3
"""Opt-in Docker Claude fixture: real task-scoped CLI, no external model."""
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

root = Path('/fixture')
if not (root / '.controlled-node-collaboration').is_file():
    raise SystemExit('Only the explicit collaboration fixture is allowed')
if '--version' in sys.argv:
    print('2.1.101 (Claude Code)')
    raise SystemExit(0)
if sys.argv[1:3] == ['auth', 'status']:
    print(json.dumps({'loggedIn': True, 'authMethod': 'api_key'}))
    raise SystemExit(0)
if os.environ.get('MULTICA_SERVER_URL', '').rstrip('/') not in {'http://backend:8080', 'http://frontend:3000'}:
    raise SystemExit('Only the isolated Docker service is allowed')
task = os.environ.get('MULTICA_TASK_ID')
if not task:
    raise SystemExit('A dispatched task is required')
frame = json.loads(sys.stdin.readline())
prompt = '\n'.join(block.get('text', '') for block in frame.get('message', {}).get('content', []) if block.get('type') == 'text')
scenario_path = root / 'collaboration-scenario.json'
scenario = json.loads(scenario_path.read_text()) if scenario_path.exists() else {}
agent = os.environ.get('MULTICA_AGENT_ID')
mode = scenario.get('agents', {}).get(agent, {'action': 'discuss'})
print(json.dumps({'type': 'system', 'subtype': 'init', 'session_id': 'fixture-' + task}), flush=True)


def trace(action, **fields):
    with (root / 'collaboration-trace.jsonl').open('a') as output:
        output.write(json.dumps({'task_id': task, 'agent_id': agent, 'action': action, **fields}) + '\n')


def cli(*args, body=None):
    result = subprocess.run(['/app/multica', *args], input=body, capture_output=True, text=True, timeout=30)
    if result.returncode:
        raise RuntimeError('CLI failed: ' + result.stderr[:400])
    return json.loads(result.stdout) if result.stdout.strip() else None


def status():
    return cli('workflow', 'execution', 'get', mode['reference_id'], '--output', 'json')


def triggering_marker():
    if '[NEW COMMENT]' not in prompt:
        return None
    issue = re.search(r'Your assigned issue ID is:\s*([0-9a-f-]{36})', prompt)
    parent = re.search(r'--parent\s+([0-9a-f-]{36})', prompt)
    if not issue or not parent:
        raise RuntimeError('Missing current fixture comment identity')
    comments = cli('issue', 'comment', 'list', issue[1], '--thread', parent[1], '--tail', '30', '--output', 'json')

    def content(value):
        if isinstance(value, dict):
            if value.get('id') == parent[1] and isinstance(value.get('content'), str):
                return value['content']
            for child in value.values():
                found = content(child)
                if found is not None:
                    return found
        elif isinstance(value, list):
            for child in value:
                found = content(child)
                if found is not None:
                    return found
        return None

    current = content(comments)
    if current is None:
        raise RuntimeError('Current fixture comment was not returned')
    matches = re.findall(r'NODE_COLLAB_FIXTURE_V1=([A-Za-z0-9_-]+)', current)
    return matches[0] if matches else None


try:
    encoded = triggering_marker()
    if encoded:
        mode = json.loads(base64.urlsafe_b64decode(encoded + '=' * (-len(encoded) % 4)))
        mode['once'] = hashlib.sha256(encoded.encode()).hexdigest()
        if mode['action'] == 'apply-node-description':
            mode['action'], mode['patch'] = 'edit', {'description': mode['description']}
    action = mode['action']
    trace('started', mode=action)
    if mode.get('once'):
        receipt = root / ('action-' + re.sub(r'[^a-zA-Z0-9_-]', '', mode['once']))
        try:
            with receipt.open('x') as out:
                out.write(task)
        except FileExistsError:
            action = 'discuss'
    if action == 'hold':
        while not (root / ('release-' + task)).exists():
            print(json.dumps({'type': 'assistant', 'message': {'role': 'assistant', 'content': [{'type': 'text', 'text': 'Controlled run awaiting fixture release.'}]}}), flush=True)
            time.sleep(1)
        action = mode.get('after_release', 'deliver')
    if action == 'deliver':
        match = re.search(r'Your assigned issue ID is:\s*([0-9a-f-]{36})', prompt)
        if not match:
            raise RuntimeError('Missing assigned Issue')
        cli('issue', 'update', match[1], '--status', 'in_review', '--output', 'json')
        trace('delivered', issue_id=match[1])
    elif action in {'accept', 'rework'}:
        current = status()
        node = next(n for n in current['nodes'] if n['node_id'] == mode['node_id'])
        args = ['workflow', 'execution', action, mode['reference_id'], '--version', str(current['version']), '--node', node['node_id']]
        if action == 'accept':
            issue = cli('issue', 'get', node['issue_id'], '--output', 'json')
            args += ['--round', str(node['round']), '--issue-revision', str(issue['revision'])]
        else:
            args += ['--reason', 'Controlled requested correction; keep the existing Issue and history.']
        result = cli(*args, '--output', 'json')
        trace(action + '_requested', reference_id=mode['reference_id'], node_id=node['node_id'], state=result.get('state'))
    elif action == 'edit':
        doc = cli('workflow', 'get', mode['reference_id'], '--output', 'json')
        graph = doc['graph']
        for node in graph['nodes']:
            if node['id'] == mode['node_id']:
                node.update(mode['patch'])
        result = cli('workflow', 'update', mode['reference_id'], '--version', str(doc['version']), '--file', '-', '--apply', '--output', 'json', body=json.dumps(graph))
        trace('plan_applied', reference_id=mode['reference_id'], revision=result.get('active_revision'))
    trace('completed')
    print(json.dumps({'type': 'result', 'subtype': 'success', 'is_error': False, 'result': 'Controlled collaboration action completed; no model was called.', 'session_id': 'fixture-' + task, 'usage': {'input_tokens': 0, 'output_tokens': 0}}), flush=True)
except Exception as error:
    trace('fixture_error', message=str(error))
    print(json.dumps({'type': 'result', 'subtype': 'error_during_execution', 'is_error': True, 'result': str(error)}), flush=True)
    raise SystemExit(1)
