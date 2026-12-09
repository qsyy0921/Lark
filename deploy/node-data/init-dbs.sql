-- Create isolated production database alongside default lark_dev
SELECT 'CREATE DATABASE lark_prod'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'lark_prod')\gexec
