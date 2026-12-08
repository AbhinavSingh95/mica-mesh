"""Capture the native CLI and installer notice inputs from a clean code checkout."""

import argparse
import ast
import json
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
from urllib.parse import unquote


TARGETS = {'//cmd/mica-mesh:mica-mesh': ('cli', 'mica-mesh'),
           '//tools/release/installer:installer': ('helper', 'installer')}
# Documentation and repository settings are not release code. The operator
# documentation is delivered as a separate, versioned artifact.
CODE = ['--', '.', ':(exclude)*.md', ':(exclude)docs/**', ':(exclude).github/**']


def command(*args):
    return subprocess.check_output(args, timeout=1800).decode()


def revision():
    if command('git', 'status', '--porcelain', '-z', '--untracked-files=all', *CODE):
        raise ValueError('Use a checkout with all candidate code committed.')
    return command('git', 'rev-parse', 'HEAD').strip()


def module_patches(text):
    """Read this project's literal go_deps.module_override patch declarations."""
    result = {}
    for rule in ast.walk(ast.parse(text)):
        if not (isinstance(rule, ast.Call) and isinstance(rule.func, ast.Attribute)
                and rule.func.attr == 'module_override' and isinstance(rule.func.value, ast.Name)
                and rule.func.value.id == 'go_deps'):
            continue
        values = {arg.arg: ast.literal_eval(arg.value) for arg in rule.keywords}
        patches = []
        for label in values.get('patches', []):
            match = re.fullmatch(r'//(third_party/patches):([\w.-]+\.patch)', label)
            if not match:
                raise ValueError('Review the patch location: ' + label)
            patches.append('project/' + '/'.join(match.groups()))
        result[values['path']] = patches
    return result


def capture_links(graph, execroot, base, output):
    targets = {str(t['id']): t['label'] for t in graph['targets']}
    links = {}
    metadata_paths = set()
    sdk_roots = set()
    for action in graph['actions']:
        label = targets[str(action['targetId'])]
        if label not in TARGETS or action['mnemonic'] != 'GoLink':
            raise ValueError('Unexpected link action: ' + label)
        role, name = TARGETS[label]
        if role in links:
            raise ValueError('Duplicate link action: ' + label)
        args = action['arguments']
        sdk_roots.add(base / args[args.index('-sdk') + 1])
        shutil.copy2(execroot / args[args.index('-o') + 1], output / name)
        links[role] = name + '.params'
        (output / links[role]).write_text('\n'.join(shlex.quote(arg) for arg in args) + '\n')
        for i, arg in enumerate(args):
            if arg == '-package_metadata':
                metadata_paths.add(args[i + 1].split('=', 1)[1])
    if set(links) != {'cli', 'helper'} or len(sdk_roots) != 1:
        raise ValueError('Both native executables must use the same Go SDK.')
    return links, metadata_paths, sdk_roots.pop()


def capture_modules(metadata_paths, execroot, base, output, patches):
    metadata = {}
    modules = []
    (output / 'metadata').mkdir()
    for original in sorted(metadata_paths):
        source = execroot / original
        record = json.loads(source.read_bytes())
        match = re.fullmatch(r'@@([\w.+-]+)//:package_metadata', record['label'])
        if not match or match[1] in ('.', '..'):
            raise ValueError('Unrecognized module metadata label: ' + record['label'])
        repo = match[1]
        purl = record['purl']
        if not purl.startswith('pkg:golang/') or '@' not in purl:
            raise ValueError('Expected a pinned Go module in ' + original)
        module_path = unquote(purl[len('pkg:golang/'):]).rsplit('@', 1)[0]
        saved = 'metadata/' + repo + '.json'
        root = 'modules/' + repo
        shutil.copyfile(source, output / saved)
        shutil.copytree(base / 'external' / repo, output / root)
        metadata[original] = saved
        modules.append({'metadata': saved, 'root': root, 'patches': patches.get(module_path, [])})
    return metadata, modules


def capture(output):
    output = output.absolute()
    head = revision()
    project_files = command('git', 'ls-files', '-z', *CODE).rstrip('\0').split('\0')
    if 'LICENSE' not in project_files:
        raise ValueError('Run capture from the Mica Mesh repository root.')
    output.mkdir()
    try:
        subprocess.run(['bazel', 'build', '--lockfile_mode=error', *TARGETS], check=True, timeout=1800)
        execroot = Path(command('bazel', 'info', 'execution_root').strip())
        base = Path(command('bazel', 'info', 'output_base').strip())
        query = 'mnemonic("GoLink", ' + ' + '.join(TARGETS) + ')'
        raw = command('bazel', 'aquery', query, '--lockfile_mode=error', '--output=jsonproto', '--noinclude_artifacts')
        (output / 'link-actions.json').write_text(raw)
        links, metadata_paths, sdk = capture_links(json.loads(raw), execroot, base, output)
        patches = module_patches(Path('MODULE.bazel').read_text())
        metadata, modules = capture_modules(metadata_paths, execroot, base, output, patches)
        (output / 'sdk').mkdir()
        for name in ('LICENSE', 'PATENTS', 'VERSION'):
            shutil.copyfile(sdk / name, output / 'sdk' / name)
        shutil.copytree(sdk / 'src', output / 'sdk/src')
        for path in project_files:
            target = output / 'project' / path
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(path, target)
        if revision() != head:
            raise ValueError('Checkout changed during capture. Repeat from the release revision.')
        manifest = {'schema': 1, 'source_identity': head, 'project_root': 'project',
                    'project_files': project_files, 'sdk_root': 'sdk',
                    'link_params': links, 'metadata_inputs': metadata, 'modules': modules}
        (output / 'sources.json').write_text(json.dumps(manifest, indent=2, sort_keys=True) + '\n')
    except BaseException:
        shutil.rmtree(output)
        raise


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True, type=Path)
    try:
        capture(parser.parse_args().output)
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        sys.exit('Notice input capture failed: ' + str(error))
