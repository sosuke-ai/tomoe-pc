"""A Tomoe transcript as WebVTT, the way Mark's transcript import reads it.

Mark (messaging-service) takes the speaker of a cue from its ``<v Name>`` span
and decodes HTML entities in the name and the text; a cue with no span keeps
the previous cue's speaker, so every cue here gets one. A line holding
``-->`` that isn't a cue timing makes the whole upload fail, so ``>`` (with
``&`` and ``<``) is always written as an entity. Consecutive cues by one speaker
2 s apart or less become one segment there.
"""

from __future__ import annotations

from tomoe_mark.protocol import Segment, Transcript

#: The name given to a line with no speaker.
UNKNOWN_SPEAKER = "Unknown speaker"

#: Longest speaker name Mark keeps, in characters.
MAX_SPEAKER = 200


def escape(text: str) -> str:
    """Text safe in a WebVTT cue or voice name: ``&``, ``<`` and ``>`` as entities."""
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def one_line(text: str) -> str:
    """Every run of white space (line breaks included) as one space: a blank
    line inside a cue would end it."""
    return " ".join(text.split())


def timestamp(ms: int) -> str:
    """Milliseconds as a WebVTT timestamp, ``HH:MM:SS.mmm``."""
    ms = max(int(ms), 0)
    hours, rest = divmod(ms, 3_600_000)
    minutes, rest = divmod(rest, 60_000)
    seconds, millis = divmod(rest, 1000)
    return f"{hours:02d}:{minutes:02d}:{seconds:02d}.{millis:03d}"


def speaker_name(seg: Segment, you_name: str | None = None) -> str:
    """Who said seg, as Mark should show it: ``you_name`` for the user's own
    lines when it is set, else the name Tomoe gave."""
    name = one_line(you_name) if seg.you and you_name and you_name.strip() else one_line(seg.speaker)
    return name[:MAX_SPEAKER].strip() or UNKNOWN_SPEAKER


def cues(t: Transcript) -> list[Segment]:
    """The segments worth sending: some text, in time order."""
    kept = [s for s in t.segments if one_line(s.text)]
    return sorted(kept, key=lambda s: (s.start_ms, s.end_ms))


def build_vtt(t: Transcript, you_name: str | None = None) -> str:
    """The transcript as a WebVTT file. An empty transcript is the header alone."""
    out = ["WEBVTT", ""]
    for seg in cues(t):
        start = max(seg.start_ms, 0)
        end = max(seg.end_ms, start)
        out.append(f"{timestamp(start)} --> {timestamp(end)}")
        out.append(f"<v {escape(speaker_name(seg, you_name))}>{escape(one_line(seg.text))}")
        out.append("")
    return "\n".join(out)
