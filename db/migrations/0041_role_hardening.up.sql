-- U-38: PG16 forbids demoting the bootstrap superuser, so least privilege is a
-- session role: the pool SET ROLEs to onionshop_app (NOLOGIN) after connect.
-- No superuser => no COPY ... PROGRAM, no pg_authid, no cross-DB reach.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='onionshop_app') THEN
    CREATE ROLE onionshop_app NOLOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB NOBYPASSRLS;
  END IF;
END $$;
GRANT USAGE ON SCHEMA public TO onionshop_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO onionshop_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO onionshop_app;
ALTER DEFAULT PRIVILEGES FOR ROLE onionshop IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO onionshop_app;
ALTER DEFAULT PRIVILEGES FOR ROLE onionshop IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO onionshop_app;
