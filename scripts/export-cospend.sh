#!/bin/sh
# Exporte les tables de Cospend depuis la base MariaDB de Nextcloud, en lecture seule :
# une section « ##TABLE nom » par table, puis un objet JSON par ligne. À lancer sur l'hôte
# qui porte le conteneur de base ; la sortie se découpe avec scripts/split-export.py.
# balances = soldes recalculés en SQL, référence indépendante pour le contrôle à l'import.
set -eu
CONTAINER="${1:-nextcloud_db}"
docker exec -i "$CONTAINER" sh -c 'mariadb -N -r --default-character-set=utf8mb4 -u root -p"$MYSQL_ROOT_PASSWORD" "$MYSQL_DATABASE"' <<'SQL'
SELECT '##TABLE projects';
SELECT JSON_OBJECT('id',id,'name',name,'user_id',user_id,'currency_name',currency_name,'archived_ts',archived_ts,'deletion_disabled',deletion_disabled,'category_sort',category_sort,'payment_mode_sort',payment_mode_sort,'auto_export',auto_export,'last_changed',last_changed) FROM oc_cospend_projects;
SELECT '##TABLE members';
SELECT JSON_OBJECT('id',id,'project_id',project_id,'name',name,'weight',weight,'activated',activated,'color',color,'user_id',user_id,'last_changed',last_changed) FROM oc_cospend_members;
SELECT '##TABLE bills';
SELECT JSON_OBJECT('id',id,'project_id',project_id,'what',what,'comment',comment,'amount',amount,'timestamp',timestamp,'payer_id',payer_id,'category_id',category_id,'payment_mode_id',payment_mode_id,'payment_mode',payment_mode,'repeat',`repeat`,'repeat_all_active',repeat_all_active,'repeat_frequency',repeat_frequency,'repeat_until',repeat_until,'deleted',deleted,'last_changed',last_changed) FROM oc_cospend_bills;
SELECT '##TABLE bill_owers';
SELECT JSON_OBJECT('id',id,'bill_id',bill_id,'member_id',member_id) FROM oc_cospend_bill_owers;
SELECT '##TABLE categories';
SELECT JSON_OBJECT('id',id,'project_id',project_id,'name',name,'color',color,'encoded_icon',encoded_icon,'order',`order`) FROM oc_cospend_categories;
SELECT '##TABLE paymentmodes';
SELECT JSON_OBJECT('id',id,'project_id',project_id,'old_id',old_id,'name',name,'color',color,'encoded_icon',encoded_icon,'order',`order`) FROM oc_cospend_paymentmodes;
SELECT '##TABLE shares';
SELECT JSON_OBJECT('id',id,'project_id',project_id,'type',type,'user_id',user_id,'access_level',access_level,'label',label,'password',password,'manually_added',manually_added) FROM oc_cospend_shares;
SELECT '##TABLE balances';
SELECT JSON_OBJECT('project_id',project_id,'member_id',member_id,'balance',SUM(v)) FROM (
  SELECT b.project_id, b.payer_id AS member_id, b.amount AS v FROM oc_cospend_bills b WHERE b.deleted=0
  UNION ALL
  SELECT b.project_id, o.member_id, -b.amount / t.w * IF(m.weight=0,1,m.weight)
  FROM oc_cospend_bills b
  JOIN oc_cospend_bill_owers o ON o.bill_id=b.id
  JOIN oc_cospend_members m ON m.id=o.member_id
  JOIN (SELECT o2.bill_id, SUM(IF(m2.weight=0,1,m2.weight)) AS w FROM oc_cospend_bill_owers o2
        JOIN oc_cospend_members m2 ON m2.id=o2.member_id GROUP BY o2.bill_id) t ON t.bill_id=b.id
  WHERE b.deleted=0
) x GROUP BY project_id, member_id;
SQL
