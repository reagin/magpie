#!/usr/bin/env python3
"""Port upstream commits onto the gateway branch.

    scripts/port-upstream.py [--check] [<from>..<to>]

With no range, the commits main has past the last one ported: the newest
Upstream: trailer on this branch, else where it left main. Each is taken as
a patch, its paths moved to where this branch keeps the same package
(MOVES), and the parts on paths this branch deleted (GONE, or any file
that isn't here) left out; a commit with nothing left is skipped. The rest
go through `git am -3`, each with an Upstream: trailer naming the commit it
came from. A conflict stops it: resolve it, `git am --continue`, and run it
again. --check only says what each commit would touch.
"""
import os
import re
import subprocess
import sys
import tempfile

# where this branch keeps an upstream package: internal/<old> -> internal/<new>
MOVES = {
    'gwmw': 'gateway/gwmw', 'gwbudget': 'gateway/gwbudget', 'routes': 'gateway/routes',
    'qoder': 'provider/qoder', 'fx': 'provider', 'claudelock': 'provider', 'iconproxy': 'provider', 'sigv4': 'provider',
    'catalog': 'provider/catalog',
    'jsmod': 'plugin/middleware', 'middleware': 'plugin/middleware', 'gitaddr': 'plugin',
    'oidc': 'access/oidc',
    'budget': 'usage/budget', 'usageapi': 'usage/usageapi', 'otlp': 'usage/otlp', 'sessions': 'usage/sessions',
    'masking': 'privacy/masking', 'maskrec': 'privacy/maskrec', 'redact': 'privacy/redact', 'pii': 'privacy/pii',
    'mcpauth': 'mcp/mcpauth', 'coderun': 'mcp/coderun',
    'claudecode': 'bridge/claudecode', 'claudetui': 'bridge/claudetui',
    'claudeseal': 'bridge/claudeseal', 'bridgesid': 'bridge/bridgesid', 'codexsummary': 'bridge/codexsummary',
    'codexcat': 'bridge/codexcat', 'tuidrive': 'bridge/tuidrive', 'tuihelper': 'bridge/tuihelper', 'tuitools': 'bridge/tuitools',
    'egress': 'gateway/egress', 'mtls': 'gateway/mtls',
    'netproxy': 'platform/netproxy', 'netguard': 'platform/netguard', 'stall': 'platform/stall', 'ghtoken': 'platform/ghtoken',
    'source': 'platform/source', 'signinpage': 'platform/signinpage',
    'appdir': 'platform/appdir', 'proc': 'platform/proc', 'filelock': 'platform/filelock', 'filememo': 'platform/filememo',
    'lastgood': 'platform/lastgood', 'steady': 'platform/steady', 'dirent': 'platform/dirent', 'edit': 'platform/edit',
    'sqlitedb': 'platform/sqlitedb', 'lazyre': 'platform/lazyre', 'capre': 'platform/capre', 'beat': 'platform/beat',
    'termsafe': 'platform/termsafe', 'notices': 'platform/notices', 'probelog': 'platform/probelog',
    'zstdidle': 'platform/zstdidle', 'dayzone': 'platform/dayzone', 'libc': 'platform/libc',
    'agentenv': 'platform/agentenv', 'desktopdir': 'platform/desktopdir', 'wslrun': 'platform/wslrun', 'testenv': 'platform/testenv',
    'library': 'mcp',  # the MCP router's servers came out of the library
}
# upstream files this branch keeps at another path
FILES = {'main.go': 'cmd/magpie/main.go', 'THIRD_PARTY_NOTICES': 'internal/platform/notices/THIRD_PARTY_NOTICES'}
# upstream paths this branch deleted
GONE = re.compile(r'^(site|docs|\.github|\.agents|native|build|plugins)/|^(LESSONS|AGENTS|CLAUDE|README\.zh-CN)\.md$|^Makefile$'
                  r'|^internal/(cli|gui|tui|agent|update|daemon|autostart|davsync|backup|stats|profile|shortcut|artifact|memory|memdistill|memembed'
                  r'|browserext|fasttools|h264|omarchy|awake|pluginrt|gwtool|codexrelay|imagemcp|browsermcp|agentplug|desktopiso|skillscan'
                  r'|androiddns|bark|ccswitchlink|chatpush|claudemem|conptypair|gatewaymode|groupshare|handoff|libshare|settingsapi|settingsmcp'
                  r'|tune|uilang|uninstall|upstream|webview2env|fonts|rosetta|winarm|applog)/|^lazyre_test\.go$|^main_test\.go$|_windows(_[a-z0-9]+)?(_test)?\.go$')
# upstream files whose code this branch keeps under another name: a change
# to one is said, to be ported by hand, with where it is here
BY_HAND = [
    (re.compile(r'^internal/library/(mcp|envref)[^/]*\.go$'), 'internal/mcp/'),
    # the window's handlers the admin page's API came from
    (re.compile(r'^internal/gui/(api|archive|caller_keys|catalog_models|group_savings(_proof)?|group_tokens|groups|key_replace'
                r'|lastproviders|masking|modelprice|openrouter_upstream|plugins|privacymodel|provgroups|provider_hide|providers(write)?'
                r'|proxies|proxycheck|speech_models|trace|usage)\.go$'), 'internal/admin/api/'),
]
MODULE = 'github.com/yetone/magpie/internal/'
names = '|'.join(sorted(MOVES, key=len, reverse=True))
PATH = re.compile(r'(?<![A-Za-z0-9_.-])((?:[ab]/)?)internal/(' + names + r')(?=/)')
IMPORT = re.compile(re.escape(MODULE) + '(' + names + r')(?=["/])')


def split(patch):
    """The patch's header and its per-file parts."""
    parts = re.split(r'(?m)^(?=diff --git )', patch)
    return parts[0], parts[1:]


def file_of(part):
    m = re.match(r'diff --git a/(\S+) b/(\S+)', part)
    return m.group(1), m.group(2)


def port(patch):
    head, parts = split(patch)
    kept, dropped = [], []
    for part in parts:
        a, b = file_of(part)
        if GONE.search(a) and GONE.search(b):
            dropped.append(b)
            continue
        part = PATH.sub(lambda m: m.group(1) + 'internal/' + MOVES[m.group(2)], part)
        for old, new in FILES.items():
            part = re.sub(r'(?m)(^diff --git a/|^--- a/|^\+\+\+ b/| b/)' + re.escape(old) + r'$', lambda m: m.group(1) + new, part)
        part = IMPORT.sub(lambda m: MODULE + MOVES[m.group(1)], part)
        na, nb = file_of(part)
        new_file = '\nnew file mode' in part.split('@@', 1)[0]
        if not new_file and not os.path.exists(na) and not os.path.exists(nb):
            dropped.append(nb)
            continue
        kept.append(part)
    return (head + ''.join(kept) if kept else None), dropped


def git(*args):
    return subprocess.run(['git', *args], capture_output=True, text=True, check=True).stdout.strip()


def last_ported():
    """The upstream commit this branch last took: its newest Upstream:
    trailer, else where it left main."""
    for line in git('log', '--format=%(trailers:key=Upstream,valueonly)', '--grep=^Upstream: ', 'HEAD').splitlines():
        if line.strip():
            return line.strip()
    return git('merge-base', 'HEAD', 'main')


def with_trailer(patch, commit):
    """patch with an Upstream: trailer naming commit in its message."""
    head, sep, rest = patch.partition('\n---\n')
    return head.rstrip('\n') + '\n\nUpstream: ' + commit + '\n' + sep + rest


def main():
    args = sys.argv[1:]
    check = '--check' in args
    args = [a for a in args if a != '--check']
    if len(args) > 1 or args and '..' not in args[0]:
        sys.exit(__doc__)
    span = args[0] if args else last_ported() + '..main'
    commits = git('rev-list', '--reverse', '--no-merges', span).split()
    for c in commits:
        subject = git('log', '-1', '--format=%h %s', c)
        patch = subprocess.run(['git', 'format-patch', '-1', '--stdout', c], capture_output=True, text=True, check=True).stdout
        ported, dropped = port(patch)
        for a in split(patch)[1]:
            for pattern, here in BY_HAND:
                if pattern.search(file_of(a)[1]):
                    print(f'hand  {subject}: {file_of(a)[1]} is in {here} here')
        if ported is None:
            print(f'skip  {subject}')
            continue
        touched = [file_of(p)[1] for p in split(ported)[1]]
        print(f'port  {subject}: {", ".join(touched)}' + (f' (left out {len(dropped)})' if dropped else ''))
        if check:
            continue
        with tempfile.NamedTemporaryFile('w', suffix='.patch', delete=False) as f:
            f.write(with_trailer(ported, c))
        r = subprocess.run(['git', 'am', '-3', f.name])
        os.unlink(f.name)
        if r.returncode != 0:
            sys.exit(f'stopped at {subject}: resolve it, git am --continue, and run again from the commit after it')


if __name__ == '__main__':
    main()
