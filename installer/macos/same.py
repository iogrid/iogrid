#!/usr/bin/env python3
"""Whether the signed programs are the ones that were sent to be signed.

    same.py <folder with the programs sent> <folder with those that came back>

A signature lies at the end of a program for each kind of processor, and the head of the
program says where. This takes both away and compares the rest, byte by byte: the tools of
Apple and others pad and round in different ways, so "codesign --remove-signature" does not
give the same file back. Every other file and its name have to be the same; the Makefile
gives them their rights. A signed app has one more: Contents/_CodeSignature/CodeResources.
"""

import os
import stat
import struct
import sys

FAT, THIN = 0xCAFEBABE, 0xFEEDFACF
SEGMENT, SIGNATURE = 0x19, 0x1D
HEAD = 32
SEAL = "Contents/_CodeSignature"


class Differs(Exception):
    pass


def is_program(data):
    return data[:4] in (struct.pack(">I", FAT), struct.pack("<I", THIN))


def kinds(data):
    """{processor: its program}"""
    if data[:4] == struct.pack("<I", THIN):
        return {struct.unpack_from("<II", data, 4): data}
    count = struct.unpack_from(">I", data, 4)[0]
    found, end = {}, 8 + 20 * count
    for n in range(count):
        cpu, sub, offset, size, _ = struct.unpack_from(">5I", data, 8 + 20 * n)
        if offset < end or offset + size > len(data) or any(data[end:offset]):
            raise Differs("there is something between its parts")
        found[cpu, sub] = data[offset : offset + size]
        end = offset + size
    if end != len(data) or len(found) != count:
        raise Differs("there is something behind its parts")
    return found


def unsigned(program):
    """What a signature does not change: (head, commands, everything from the first section on)."""
    magic, cpu, sub, kind, count, size, flags, zero = struct.unpack_from("<8I", program)
    if magic != THIN:
        raise Differs("a part of it is no program for 64 bits")
    commands, at, first, last, sign = [], HEAD, len(program), None, None
    for _ in range(count):
        what, length = struct.unpack_from("<II", program, at)
        if length < 8 or at + length > HEAD + size:
            raise Differs("its head is broken")
        command = bytearray(program[at : at + length])
        if what == SIGNATURE:
            if sign:
                raise Differs("it has two signatures")
            sign = struct.unpack_from("<II", command, 8)
        else:
            if what == SEGMENT:
                name = bytes(command[8:24]).rstrip(b"\0")
                sections = struct.unpack_from("<I", command, 64)[0]
                for n in range(sections):
                    offset = struct.unpack_from("<I", command, 72 + 80 * n + 48)[0]
                    first = min(first, offset or first)
                if name == b"__LINKEDIT":
                    start, length_there = struct.unpack_from("<QQ", command, 40)
                    last = start + length_there
                    command[32:40] = command[48:56] = bytes(8)  # its size grows with the signature
            commands.append(bytes(command))
        at += length
    if at != HEAD + size or any(program[at:first]):
        raise Differs("there is something behind its head")
    if last != len(program):
        raise Differs("there is something behind its end")
    end = len(program)
    if sign:
        end, length = sign
        if end + length != len(program):
            raise Differs("there is something behind its signature")
    return (magic, cpu, sub, kind, flags, zero), commands, program[first:end]


def compare(sent, back):
    ours, theirs = kinds(sent), kinds(back)
    if ours.keys() != theirs.keys():
        raise Differs("it is for other processors")
    for processor, program in ours.items():
        head, commands, body = unsigned(program)
        its_head, its_commands, its_body = unsigned(theirs[processor])
        if (head, commands) != (its_head, its_commands):
            raise Differs("its head is another one")
        # A signature begins at a multiple of 16.
        more = its_body[len(body) :]
        if its_body[: len(body)] != body or len(more) > 15 or any(more):
            raise Differs("its code or its data is another one")


def files(folder):
    found = {}
    for where, folders, names in os.walk(folder):
        for name in folders + names:
            path = os.path.join(where, name)
            found[os.path.relpath(path, folder)] = stat.S_IFMT(os.lstat(path).st_mode)
    return found


def main(sent, back):
    ours, theirs = files(sent), files(back)
    seals = {f"{name}/{SEAL}{more}" for name in ours if name.endswith(".app") for more in ("", "/CodeResources")}
    for name in sorted(ours.keys() | theirs.keys()):
        if name in seals and name not in ours:
            continue
        kind = ours.get(name)
        if kind != theirs.get(name) or kind not in (stat.S_IFDIR, stat.S_IFREG):
            raise Differs(f"{name}: it is new, it is gone, or it is no file any more")
        if kind == stat.S_IFDIR:
            continue
        with open(os.path.join(sent, name), "rb") as a, open(os.path.join(back, name), "rb") as b:
            a, b = a.read(), b.read()
        if a != b:
            if not is_program(a) or not is_program(b):
                raise Differs(f"{name}: it is another file")
            try:
                compare(a, b)
            except (Differs, struct.error) as why:
                raise Differs(f"{name}: {why}") from why
        print(f"same.py: {name} is the one that was sent")


if __name__ == "__main__":
    try:
        main(*sys.argv[1:])
    except Differs as why:
        sys.exit(f"same.py: {why}")
