import sys, re
text = sys.stdin.read()
text = re.sub(r'published: "(\d+)"', r'published: \1', text)
text = re.sub(r'^\s*name: \S+\n', '', text, flags=re.MULTILINE)
text = re.sub(r'^\s*bind: \{\}\n', '', text, flags=re.MULTILINE)
sys.stdout.write(text)