"""tomoe-mark: a Tomoe plug-in that sends a meeting's transcript to Mark.

Tomoe runs ``tomoe-mark`` for each push and hands it the meeting as JSON on
standard input (docs/transcript-plugins.md in the Tomoe repository); it uploads
the meeting to Mark as WebVTT through the Opal agent SDK's
``client.transcripts`` and prints a receipt.
"""

__version__ = "0.1.0"
