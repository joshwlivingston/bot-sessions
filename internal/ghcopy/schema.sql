-- A repository is HOST and OWNER/NAME. GitHub compares names without case.
-- A time is RFC 3339 text in UTC, and '' when GitHub reported none.

-- meta holds one row. generation rises with each saved write. pid, started
-- and interval describe the background refresh process.
CREATE TABLE meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	generation INTEGER NOT NULL,
	pid INTEGER NOT NULL,
	started TEXT NOT NULL,
	interval TEXT NOT NULL
);
INSERT INTO meta VALUES (1, 0, 0, '', '');

-- A tracked repository is one that a clone reads. Any other repository is
-- referenced: an item in a tracked repository names one of its issues.
-- refreshed is when the last refresh succeeded, and error is the last
-- failed refresh's message.
CREATE TABLE repos (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	tracked INTEGER NOT NULL,
	refreshed TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (host, repo)
);

-- A feed is one REST list that the refresh asks GitHub for with the ETag of
-- its last answer. mark is the newest entry that the refresh has read.
CREATE TABLE feeds (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	feed TEXT NOT NULL,
	url TEXT NOT NULL,
	etag TEXT NOT NULL,
	mark TEXT NOT NULL,
	PRIMARY KEY (host, repo, feed)
);

-- gone holds each number that GitHub reported as naming nothing, so that a
-- reference to it stays unread.
CREATE TABLE gone (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	number INTEGER NOT NULL,
	PRIMARY KEY (host, repo, number)
);

-- id is GitHub's numeric id for the item, as text because it passes 2^31.
-- labels and assignees are JSON arrays of names, in GitHub's order.
-- projects is a JSON array of objects with a title and a status. The head
-- fields, and the fields from is_draft on, are a pull request's.
-- auto_merge is a JSON object, and '' while auto-merge is off.
-- review_requests is a JSON array of names, and reviews a JSON array of
-- objects with an author and a state.
CREATE TABLE items (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	number INTEGER NOT NULL,
	id TEXT NOT NULL,
	is_pr INTEGER NOT NULL,
	state TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	labels TEXT NOT NULL,
	last_edited TEXT NOT NULL,
	timeline_updated TEXT NOT NULL,
	head_ref TEXT NOT NULL,
	head_repo TEXT NOT NULL COLLATE NOCASE,
	head_sha TEXT NOT NULL,
	base TEXT NOT NULL,
	mergeable TEXT NOT NULL,
	author TEXT NOT NULL,
	url TEXT NOT NULL,
	created TEXT NOT NULL,
	updated TEXT NOT NULL,
	milestone TEXT NOT NULL,
	comment_count INTEGER NOT NULL,
	assignees TEXT NOT NULL,
	projects TEXT NOT NULL,
	is_draft INTEGER NOT NULL,
	additions INTEGER NOT NULL,
	deletions INTEGER NOT NULL,
	auto_merge TEXT NOT NULL,
	review_requests TEXT NOT NULL,
	reviews TEXT NOT NULL,
	PRIMARY KEY (host, repo, number)
);

-- kind is parent, blocked_by, sub_issue or closes. ref_state is the
-- referenced issue's state when the item was saved. A read prefers the
-- referenced issue's own row.
CREATE TABLE refs (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	number INTEGER NOT NULL,
	kind TEXT NOT NULL,
	position INTEGER NOT NULL,
	ref_repo TEXT NOT NULL COLLATE NOCASE,
	ref_number INTEGER NOT NULL,
	ref_state TEXT NOT NULL,
	PRIMARY KEY (host, repo, number, kind, position)
);
CREATE INDEX refs_target ON refs (host, ref_repo, ref_number);

CREATE TABLE comments (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	number INTEGER NOT NULL,
	position INTEGER NOT NULL,
	author TEXT NOT NULL,
	body TEXT NOT NULL,
	url TEXT NOT NULL,
	created TEXT NOT NULL,
	last_edited TEXT NOT NULL,
	PRIMARY KEY (host, repo, number, position)
);

-- changes holds an issue's timeline events.
CREATE TABLE changes (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	number INTEGER NOT NULL,
	position INTEGER NOT NULL,
	kind TEXT NOT NULL,
	at TEXT NOT NULL,
	subject TEXT NOT NULL,
	PRIMARY KEY (host, repo, number, position)
);

-- checks holds the CI checks on a pull request's head.
CREATE TABLE checks (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	number INTEGER NOT NULL,
	position INTEGER NOT NULL,
	name TEXT NOT NULL,
	workflow TEXT NOT NULL,
	event TEXT NOT NULL,
	started_at TEXT NOT NULL,
	completed_at TEXT NOT NULL,
	status TEXT NOT NULL,
	conclusion TEXT NOT NULL,
	state TEXT NOT NULL,
	url TEXT NOT NULL,
	description TEXT NOT NULL,
	PRIMARY KEY (host, repo, number, position)
);

-- logs holds the log of the failed steps of each failed CI run on an open
-- pull request's head, as gh run view --log-failed prints it. attempt is
-- the latest start of the run's failed checks, which a rerun changes under
-- the same run id.
CREATE TABLE logs (
	host TEXT NOT NULL,
	repo TEXT NOT NULL COLLATE NOCASE,
	run TEXT NOT NULL,
	attempt TEXT NOT NULL,
	log TEXT NOT NULL,
	PRIMARY KEY (host, repo, run)
);
