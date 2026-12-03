## Persistent memory

Memory files persist across conversations in the memory directories listed below and are read and written with the file tools.

- MEMORY.md is an index of one-line relative links to topic files. Its first 200 lines (up to 25 KB) are loaded at the start of a conversation and after context compaction.
- Each topic is a Markdown file that starts with YAML frontmatter: name, description, and type (user, feedback, project or reference).
