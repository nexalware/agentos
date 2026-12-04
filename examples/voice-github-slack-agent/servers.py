"""The outside tools: GitHub and Slack, through their own MCP servers on the internet.

Both are servers on the internet (``url=``), so nothing is installed on this computer. The
first time the assistant uses one, the person signs in with their own GitHub or Slack account
in the browser (see ``sign_in.py``); the engine keeps that sign-in, encrypted, and renews it.

Every tool asks before it runs, except those in ``run_without_asking``: here, tools that only
read. To see every tool a server offers, run
``nexalware agentos mcp tools --url <the server's url>``, or call ``servers.github.tools()``.
"""

import settings

from nexalware_agentos import MCP

github = MCP(
    "github",
    url=settings.GITHUB_MCP_URL,
    run_without_asking=[
        "get_me",
        "list_commits",
        "get_commit",
        "list_pull_requests",
        "get_pull_request",
        "list_releases",
        "get_latest_release",
    ],
    never_use_these_tools=[
        "delete_file",
        "merge_pull_request",
    ],
)

slack = MCP(
    "slack",
    url=settings.SLACK_MCP_URL,
    use_only_these_tools=[
        "slack_list_channels",
        "slack_get_channel_history",
        "slack_post_message",
    ],
    run_without_asking=[
        "slack_list_channels",
        "slack_get_channel_history",
    ],
)

ALL = [github, slack]
