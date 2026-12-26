# What DataHelmsman is for

## Why

A backend developer switches all day between different admin tools (MongoDB
Compass, DbGate, web consoles, ...) just to look at the data their program works
with. Each has its own binary or website and its own layout. Whether the source
is a document database, a SQL database, a file service or a local folder hardly
matters from that side: it is data the program processes.

DataHelmsman offers the basics for all of them in one place: browse, filter,
create, change and delete, without going deep into the specifics of each
service.

## For whom

First for the author. Other developers who are not database specialists may
find it useful too.

## Three things it has to do well

1. Give a quick overview of the data that exists.
2. Create a database, table or bucket quickly.
3. Copy data from another stage into one's own development stage, to work
   with it.

## Form

The desktop app comes first. The multi-user server is for larger projects with
several data sources, where a team shares connections instead of everybody
configuring them again.

## Data sources

- **Focus of the beta:** MongoDB, PostgreSQL, MySQL, SQL Server, SQLite, Redis,
  S3 and files (local and SFTP).
- **Nice to have, not the focus:** everything else.

## Agents

An agent can be told to do something through DataHelmsman without getting the
credentials of the sources. Each source says whether the agent may not access
it, only read, or also write.

## What it is not

It does not replace any of the specialised tools. Those are good at their own
job, and usually carry much more than the basics need.

## Principles

- Robust and secure.
- Losing data is not acceptable.
- Comfort and security must not exclude each other.

## Where it should be in a year

The author uses it and gets their tasks done with it. If others like it too,
that is more than hoped for. It is a side project next to the actual job; how
much care it gets will show.
