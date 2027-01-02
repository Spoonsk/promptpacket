"""Independent synthetic repository publication-governance probe."""
import sys,tempfile,subprocess,os,pathlib,json,datetime
binary=str(pathlib.Path(sys.argv[1]).resolve())
b=pathlib.Path(tempfile.mkdtemp(prefix='pp-policy-')); h=b/'home';h.mkdir();r=b/'repo';remote=b/'remote.git'
env={'PATH':'/usr/bin:/bin','HOME':str(h),'XDG_CONFIG_HOME':str(h/'config'),'XDG_DATA_HOME':str(h/'data'),'GIT_CONFIG_NOSYSTEM':'1','GIT_TERMINAL_PROMPT':'0','GIT_AUTHOR_NAME':'Synthetic reviewer','GIT_AUTHOR_EMAIL':'test@example.invalid','GIT_COMMITTER_NAME':'Synthetic reviewer','GIT_COMMITTER_EMAIL':'test@example.invalid'}
def run(*args,cwd=r): return subprocess.run(args,cwd=cwd,env=env,text=True,capture_output=True,timeout=30)
def ok(*args,cwd=r):
 p=run(*args,cwd=cwd);assert p.returncode==0,(args,p.stderr,p.stdout);return p
ok('git','init','-q','--bare','-b','main',str(remote),cwd=b);ok('git','init','-q','-b','main',str(r),cwd=b);ok('git','remote','add','origin',str(remote));ok(binary,'init','--accept-public-repo','repo','--no-review-skill')
config=ok(binary,'config','--json').stdout
print('Default reasoningTailCapture:',[v for v in json.loads(config)['settings'] if v['key']=='reasoningTailCapture'])
spool=r/'.git/promptpacket/pending.json';spool.parent.mkdir(parents=True,exist_ok=True)
def entry(id):
 spool.write_text(json.dumps({'entries':[{'schemaVersion':'promptpacket-log/0.2','entryId':id,'conversation':{'source':'opencode','id':'synthetic'},'sequence':1,'timestamp':datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%S.000Z'),'prompt':'Synthetic confidential product codename: TEST-ORCHID-ALPHA','reasoningTail':'Synthetic reasoning marker','model':{'name':'Synthetic model','rawId':'synthetic'}}]}))
entry('prior');(r/'before.txt').write_text('synthetic');ok('git','add','before.txt');ok('git','commit','-m','prior note'); prior=json.loads(ok(binary,'extract','HEAD').stdout);print('Prior note has reasoning tail:',bool(prior['entries'][0].get('reasoningTail')))
(r/'.promptpacket.json').write_text(json.dumps({'orgPolicy':{'source':'https://127.0.0.1:1/synthetic-policy.git','path':'policy.json','commit':'a'*40,'sha256':'sha256:'+'b'*64}}))
entry('missing-policy');(r/'after.txt').write_text('synthetic');ok('git','add','after.txt');c=ok('git','commit','-m','commit without policy cache');print('Code commit exit',c.returncode,'warnings',c.stderr.strip());after=json.loads(ok(binary,'extract','HEAD').stdout);print('New note state:',after['state'],'pending retained:',spool.exists())
ok('git','push','-u','origin','main')
p=run(binary,'publish','--push','--json');print('Explicit publication exit:',p.returncode, 'stderr:',p.stderr.strip())
print('Remote notes exist:',run('git','show-ref','--verify','--quiet','refs/notes/promptpacket',cwd=remote).returncode==0)
