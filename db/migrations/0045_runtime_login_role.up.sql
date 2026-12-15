-- U-153: a NON-superuser LOGIN principal for the runtime.
-- Why this is needed on top of 0041: SET ROLE is governed by session_user, not
-- current_user, and "if the session user is a superuser, any role can be selected".
-- Authenticating as the bootstrap superuser and dropping to onionshop_app therefore
-- contains accidents, NOT an adversary: any injected SQL can issue SET ROLE onionshop
-- and regain superuser (proven: current_user went back to onionshop with rolsuper=true).
-- This role is a MEMBER of onionshop_app, so the existing grants and default privileges
-- apply unchanged, and SET ROLE onionshop is refused because it is neither superuser
-- nor a member. The password is NEVER in a migration; install.sh sets it from .env.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='onionshop_run') THEN
    CREATE ROLE onionshop_run LOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB NOBYPASSRLS;
  END IF;
END $$;
GRANT onionshop_app TO onionshop_run;
GRANT USAGE ON SCHEMA public TO onionshop_run;
