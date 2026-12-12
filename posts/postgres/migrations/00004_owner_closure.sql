-- +goose Up
CREATE TABLE community_posts.closed_owners (
    owner_hash text PRIMARY KEY,
    closure_hash text NOT NULL
);
CREATE INDEX comments_owner ON community_posts.comments(author_issuer, author_subject);
CREATE INDEX boya_materials_owner ON community_posts.boya_materials(author_issuer, author_subject);
CREATE INDEX reactions_owner ON community_posts.reactions(actor_issuer, actor_subject);
