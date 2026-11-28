"""tomoe-mark: a Tomoe plug-in that sends a meeting's transcript to Mark.

Tomoe runs ``tomoe-mark`` for each push and hands it the meeting as JSON on
standard input (docs/transcript-plugins.md in the Tomoe repository), WebVTT
included; it uploads that WebVTT to Mark through the Opal agent SDK's
``client.transcripts`` and prints a receipt.
"""

__version__ = "0.1.0"

try:  # written by build.sh into the binary it builds
    from tomoe_mark._build import VERSION as __version__  # type: ignore[no-redef]
except ImportError:
    pass
