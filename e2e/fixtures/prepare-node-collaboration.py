"""LDAP/member fixtures for one explicitly selected local Docker project."""
import argparse
import json
import subprocess
import shutil
import urllib.request

parser = argparse.ArgumentParser()
parser.add_argument('--run', action='store_true', required=True, help='Explicitly enable local test account setup')
parser.add_argument('--project', default='multica-workflow-confirmation-20261110')
parser.add_argument('--origin', default='http://localhost:19221')
parser.add_argument('--workspace', required=True)
args = parser.parse_args()
from urllib.parse import urlparse
target=urlparse(args.origin)
assert target.scheme=='http' and target.hostname in ('localhost','127.0.0.1') and target.port, 'Only explicit loopback fixture URLs are allowed'
assert args.project.startswith(('multica-workflow-','multica-ldap-local-','multica-demo-test')), 'Only local test projects are allowed'
docker=shutil.which('docker')
assert docker,'Docker is required'
ldap_container=args.project+'-ldap-1'
config=json.loads(subprocess.check_output([docker,'inspect',ldap_container,args.project+'-backend-1'],text=True))
assert all(c['Config']['Labels']['com.docker.compose.project']==args.project for c in config)
ldap_env=dict(item.split('=',1) for item in config[0]['Config']['Env'])
backend_env=dict(item.split('=',1) for item in config[1]['Config']['Env'])
assert ldap_env['LDAP_DOMAIN']=='workflow.test' and backend_env['LDAP_URL']=='ldap://ldap:389', 'The directory must be the isolated mock'
ldap=[docker,'exec','-i',ldap_container]
origin = args.origin
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def api(path, token=None, body=None):
    headers = {'Content-Type': 'application/json'}
    if token:
        headers['Authorization'] = 'Bearer ' + token
    request = urllib.request.Request(origin + path, headers=headers,
                                    data=None if body is None else json.dumps(body).encode())
    with opener.open(request, timeout=20) as response:
        return json.load(response)


admin = api('/auth/ldap', body={'username': 'admin', 'password': 'admin'})
workspace = next(w for w in api('/api/workspaces', admin['token']) if w['slug'] == args.workspace)
base = ['-x', '-H', 'ldap://127.0.0.1:389', '-D', 'cn=admin,dc=workflow,dc=test', '-w', 'admin']
result = []
for username in ('alice', 'bob'):
    dn = 'uid=' + username + ',ou=people,dc=workflow,dc=test'
    lookup = subprocess.run([*ldap, 'ldapsearch', *base, '-LLL', '-b', dn, '-s', 'base', 'dn'], capture_output=True, text=True)
    if lookup.returncode == 32:
        entry = '\n'.join(['dn: ' + dn, 'objectClass: inetOrgPerson', 'cn: Local ' + username.title(), 'sn: ' + username.title(), 'uid: ' + username, 'mail: ' + username + '@workflow.test', 'employeeType: active', 'userPassword: ' + username, ''])
        subprocess.run([*ldap, 'ldapadd', *base], input=entry, text=True, capture_output=True, check=True)
    else:
        assert lookup.returncode == 0, 'LDAP lookup failed'
    user = api('/auth/ldap', body={'username': username, 'password': username})
    if not any(w['id'] == workspace['id'] for w in api('/api/workspaces', user['token'])):
        invitations = api('/api/invitations', user['token'])
        pending = next((i for i in invitations if i['workspace_id'] == workspace['id']), None)
        if pending is None:
            pending = api('/api/workspaces/' + workspace['id'] + '/members', admin['token'], {'email': user['user']['email'], 'role': 'member'})
        api('/api/invitations/' + pending['id'] + '/accept', user['token'], {})
    member = next(m for m in api('/api/workspaces/' + workspace['id'] + '/members', admin['token']) if m['user_id'] == user['user']['id'])
    assert member['role'] == 'member', 'Test actors must remain ordinary members'
    result.append({'username': username, 'user_id': user['user']['id'], 'role': member['role']})
print(json.dumps({'workspace': workspace['slug'], 'members': result}, ensure_ascii=False))
