-- Addendum A (piece T1): teams, team memberships, and events.team_id.
--
-- Every team reference carries the org id, so the database itself refuses a team of
-- another org as a parent, as a membership's team, or as an event's team.

CREATE TABLE teams (
    seq            bigserial   NOT NULL UNIQUE,
    id             text        PRIMARY KEY,
    org_id         text        NOT NULL REFERENCES orgs (id),
    name           text        NOT NULL,
    parent_team_id text,                         -- null for a root team
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT teams_id_org_key UNIQUE (id, org_id),
    -- NO ACTION: a team with child teams cannot be deleted
    CONSTRAINT teams_parent_fkey FOREIGN KEY (parent_team_id, org_id) REFERENCES teams (id, org_id)
);
CREATE INDEX teams_org_parent_idx ON teams (org_id, parent_team_id);

-- Deleting a team removes its memberships; removing a user from the org removes them from
-- all its teams. Both are cascades, so no code path can leave one behind.
CREATE TABLE team_members (
    seq        bigserial   NOT NULL UNIQUE,
    team_id    text        NOT NULL,
    org_id     text        NOT NULL,
    user_id    text        NOT NULL,
    role       text        NOT NULL CHECK (role IN ('lead', 'member')),
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT team_members_pkey PRIMARY KEY (team_id, user_id),
    CONSTRAINT team_members_team_fkey FOREIGN KEY (team_id, org_id) REFERENCES teams (id, org_id) ON DELETE CASCADE,
    CONSTRAINT team_members_member_fkey FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE CASCADE
);
CREATE INDEX team_members_org_user_idx ON team_members (org_id, user_id);

-- NO ACTION: a team that still has events (cancelled ones too, D17) cannot vanish.
ALTER TABLE events ADD COLUMN team_id text;
ALTER TABLE events ADD CONSTRAINT events_team_fkey FOREIGN KEY (team_id, org_id) REFERENCES teams (id, org_id);
CREATE INDEX events_org_team_idx ON events (org_id, team_id);
