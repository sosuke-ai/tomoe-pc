"""WebVTT building, checked against a port of Mark's own VTT reader."""

from __future__ import annotations

import html
import re

from conftest import request_bytes

from tomoe_mark.protocol import Segment, Transcript, parse_request
from tomoe_mark.vtt import UNKNOWN_SPEAKER, build_vtt, timestamp

# messaging-service internal/service/transcript_content.go, parseVTT.
VTT_TIMING = re.compile(r"^((?:\d+:)?\d{2}:\d{2}\.\d{3})\s+-->\s+((?:\d+:)?\d{2}:\d{2}\.\d{3})")
VTT_VOICE = re.compile(r"<v(?:\.[^ >]*)?\s+([^>]*)>")
VTT_TAG = re.compile(r"</?[^>]+>")


def mark_reads(vtt: str) -> list[tuple[str, str, str, str]]:
    """(start, end, speaker, text) of each cue, as Mark's reader takes them
    (before it merges a speaker's close cues). Fails as Mark would on a line
    that holds --> but is no timing."""
    lines = vtt.replace("\r\n", "\n").split("\n")
    assert lines[0].startswith("WEBVTT")
    cues = []
    speaker = ""
    i = 1
    while i < len(lines):
        m = VTT_TIMING.match(lines[i].strip())
        if not m:
            assert "-->" not in lines[i], f"Mark would refuse line {i + 1}: {lines[i]!r}"
            i += 1
            continue
        text = []
        while i + 1 < len(lines) and lines[i + 1].strip():
            i += 1
            v = VTT_VOICE.search(lines[i])
            if v:
                speaker = html.unescape(v.group(1)).strip()
            t = html.unescape(VTT_TAG.sub("", lines[i])).strip()
            if t:
                text.append(t)
        cues.append((m.group(1), m.group(2), speaker, " ".join(text)))
        i += 1
    return cues


def transcript(*segments: Segment) -> Transcript:
    return Transcript(session_id="s", title="t", started_at=None, segments=segments)


def test_speakers_and_you_name() -> None:
    t = parse_request(request_bytes()).transcript
    assert t is not None
    assert mark_reads(build_vtt(t, you_name="Robin Vale")) == [
        ("00:00:00.500", "00:00:01.750", "Robin Vale", "Shall we start?"),
        ("00:00:02.000", "00:00:04.200", "Kai Moreno", "Yes. The release --> Friday."),
        ("00:00:05.000", "00:00:06.000", "Person 2", "Sounds good & <fine>."),
    ]
    # Without you_name the user's lines keep Tomoe's label.
    assert mark_reads(build_vtt(t))[0][2] == "You"


def test_escapes_arrows_and_markup() -> None:
    vtt = build_vtt(transcript(Segment(0, 1000, "A <b>&</b> --> B", "x --> y <i>z</i> & w")))
    body = vtt.split("\n")[3]
    assert body == "<v A &lt;b&gt;&amp;&lt;/b&gt; --&gt; B>x --&gt; y &lt;i&gt;z&lt;/i&gt; &amp; w"
    assert mark_reads(vtt) == [("00:00:00.000", "00:00:01.000", "A <b>&</b> --> B", "x --> y <i>z</i> & w")]


def test_multi_line_text_stays_one_cue() -> None:
    vtt = build_vtt(transcript(Segment(0, 1000, "Kai\nMoreno", "first line\n\nsecond\tline  "), Segment(2000, 3000, "Ann", "next")))
    assert mark_reads(vtt) == [
        ("00:00:00.000", "00:00:01.000", "Kai Moreno", "first line second line"),
        ("00:00:02.000", "00:00:03.000", "Ann", "next"),
    ]


def test_every_cue_names_its_speaker() -> None:
    # Mark gives a cue with no <v> the previous cue's speaker: a line with
    # no speaker must not end up as Kai's.
    vtt = build_vtt(transcript(Segment(0, 1000, "Kai", "one"), Segment(1000, 2000, "  ", "two")))
    assert [c[2] for c in mark_reads(vtt)] == ["Kai", UNKNOWN_SPEAKER]


def test_empty_and_blank_segments() -> None:
    assert build_vtt(transcript()) == "WEBVTT\n"
    assert build_vtt(transcript(Segment(0, 1000, "Kai", " \n "))) == "WEBVTT\n"


def test_order_and_timings() -> None:
    vtt = build_vtt(transcript(Segment(3_725_042, 3_725_000, "B", "late, end before start"), Segment(10, 20, "A", "early")))
    assert mark_reads(vtt) == [
        ("00:00:00.010", "00:00:00.020", "A", "early"),
        ("01:02:05.042", "01:02:05.042", "B", "late, end before start"),
    ]
    assert timestamp(-5) == "00:00:00.000"
    assert timestamp(100 * 3_600_000) == "100:00:00.000"


def test_long_speaker_names_are_cut() -> None:
    vtt = build_vtt(transcript(Segment(0, 1, "x" * 500, "hi")))
    assert len(mark_reads(vtt)[0][2]) == 200
